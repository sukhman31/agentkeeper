package lease

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/agentkeeper/daemon/gen/agentkeeper/v1"
	"github.com/agentkeeper/daemon/internal/eventbus"
	"github.com/agentkeeper/daemon/internal/store"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	leaseKeyPrefix = "lease:"
	defaultTTL     = 60 * time.Second
)

// Manager handles distributed task leases with fencing token guarantees.
type Manager struct {
	st  store.Store
	bus *eventbus.Bus

	// token is a global monotonically increasing counter. Every Acquire call
	// increments it atomically. The value is embedded in the lease so that
	// a writer with a stale (lower) token can be rejected by the holder check
	// in Renew and Release.
	token atomic.Uint64

	mu          sync.Mutex
	leaseExpiry map[string]time.Time           // task_id → when the lease expires
	agentLeases map[string]map[string]struct{} // agent_id → set of held task_ids
}

// ActiveCount returns the number of leases currently held.
func (m *Manager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.leaseExpiry)
}

// LeaseSummary is a lightweight snapshot used by the dashboard.
type LeaseSummary struct {
	TaskID        string
	HolderAgentID string
	ExpiresAt     time.Time
}

// ActiveLeases returns a snapshot of all currently held leases.
func (m *Manager) ActiveLeases() []LeaseSummary {
	m.mu.Lock()
	defer m.mu.Unlock()

	taskToAgent := make(map[string]string, len(m.leaseExpiry))
	for agentID, tasks := range m.agentLeases {
		for taskID := range tasks {
			taskToAgent[taskID] = agentID
		}
	}

	out := make([]LeaseSummary, 0, len(m.leaseExpiry))
	for taskID, expiry := range m.leaseExpiry {
		out = append(out, LeaseSummary{
			TaskID:        taskID,
			HolderAgentID: taskToAgent[taskID],
			ExpiresAt:     expiry,
		})
	}
	return out
}

// New creates a Manager and starts two background goroutines:
// one that sweeps expired leases and one that listens for agent.died events.
func New(ctx context.Context, st store.Store, bus *eventbus.Bus) *Manager {
	m := &Manager{
		st:          st,
		bus:         bus,
		leaseExpiry: make(map[string]time.Time),
		agentLeases: make(map[string]map[string]struct{}),
	}
	go m.sweepExpired(ctx)
	go m.watchAgentDeath(ctx)
	return m
}

// Acquire attempts to claim task_id for agentID.
// Returns the lease and acquired=true if the CAS succeeded.
// Returns the existing lease and acquired=false if already held by another agent.
func (m *Manager) Acquire(ctx context.Context, taskID, agentID string, ttl time.Duration) (*pb.Lease, bool, error) {
	if ttl <= 0 {
		ttl = defaultTTL
	}

	token := m.token.Add(1)
	now := time.Now()
	lease := &pb.Lease{
		TaskId:        taskID,
		HolderAgentId: agentID,
		Token:         &pb.FencingToken{Value: token},
		AcquiredAt:    timestamppb.New(now),
		ExpiresAt:     timestamppb.New(now.Add(ttl)),
	}

	data, err := proto.Marshal(lease)
	if err != nil {
		return nil, false, fmt.Errorf("marshal lease: %w", err)
	}

	// old=nil means "only write if the key does not exist".
	swapped, err := m.st.CompareAndSwap(ctx, leaseKeyPrefix+taskID, nil, data)
	if err != nil {
		return nil, false, fmt.Errorf("cas lease: %w", err)
	}

	if !swapped {
		// Another agent holds this lease — return current holder info.
		current, err := m.loadLease(ctx, taskID)
		if err != nil {
			return nil, false, err
		}
		return current, false, nil
	}

	m.mu.Lock()
	m.leaseExpiry[taskID] = now.Add(ttl)
	if m.agentLeases[agentID] == nil {
		m.agentLeases[agentID] = make(map[string]struct{})
	}
	m.agentLeases[agentID][taskID] = struct{}{}
	m.mu.Unlock()

	m.bus.Publish(ctx, "lease.acquired", lease) //nolint:errcheck
	return lease, true, nil
}

// Renew extends the TTL of an existing lease.
// The caller must present the fencing token from the original Acquire response.
// Token mismatch means another agent has since acquired the lease.
func (m *Manager) Renew(ctx context.Context, taskID, agentID string, token uint64, ttl time.Duration) (*pb.Lease, error) {
	lease, err := m.loadLease(ctx, taskID)
	if err != nil {
		return nil, fmt.Errorf("lease %s not found", taskID)
	}
	if err := m.checkOwnership(lease, agentID, token); err != nil {
		return nil, err
	}

	if ttl <= 0 {
		ttl = defaultTTL
	}
	lease.ExpiresAt = timestamppb.New(time.Now().Add(ttl))

	if err := m.saveLease(ctx, lease); err != nil {
		return nil, err
	}

	m.mu.Lock()
	m.leaseExpiry[taskID] = lease.ExpiresAt.AsTime()
	m.mu.Unlock()

	m.bus.Publish(ctx, "lease.renewed", lease) //nolint:errcheck
	return lease, nil
}

// Release relinquishes a lease. Token must match the value from Acquire.
func (m *Manager) Release(ctx context.Context, taskID, agentID string, token uint64) error {
	lease, err := m.loadLease(ctx, taskID)
	if err != nil {
		return fmt.Errorf("lease %s not found", taskID)
	}
	if err := m.checkOwnership(lease, agentID, token); err != nil {
		return err
	}

	if err := m.st.Delete(ctx, leaseKeyPrefix+taskID); err != nil {
		return err
	}

	m.mu.Lock()
	delete(m.leaseExpiry, taskID)
	if tasks, ok := m.agentLeases[agentID]; ok {
		delete(tasks, taskID)
	}
	m.mu.Unlock()

	m.bus.Publish(ctx, "lease.released", lease) //nolint:errcheck
	return nil
}

// sweepExpired ticks every 500ms and expires leases whose TTL has elapsed.
func (m *Manager) sweepExpired(ctx context.Context) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.checkExpired(ctx)
		}
	}
}

func (m *Manager) checkExpired(ctx context.Context) {
	now := time.Now()

	m.mu.Lock()
	var expired []string
	for taskID, expiry := range m.leaseExpiry {
		if now.After(expiry) {
			expired = append(expired, taskID)
			delete(m.leaseExpiry, taskID)
		}
	}
	m.mu.Unlock()

	for _, taskID := range expired {
		lease, err := m.loadLease(ctx, taskID)
		if err != nil {
			continue
		}
		m.st.Delete(ctx, leaseKeyPrefix+taskID) //nolint:errcheck

		m.mu.Lock()
		if tasks, ok := m.agentLeases[lease.HolderAgentId]; ok {
			delete(tasks, taskID)
		}
		m.mu.Unlock()

		m.bus.Publish(ctx, "lease.expired", lease) //nolint:errcheck
	}
}

// watchAgentDeath subscribes to agent.died events and releases all leases
// held by the dead agent. This is the automatic cleanup that prevents
// tasks from being stuck when an agent crashes without calling Release.
func (m *Manager) watchAgentDeath(ctx context.Context) {
	sub := m.bus.Subscribe(ctx, []string{"agent.died"})
	for event := range sub.Ch() {
		var info pb.AgentInfo
		if err := event.Payload.UnmarshalTo(&info); err != nil {
			continue
		}
		m.releaseAllForAgent(ctx, info.AgentId)
	}
}

func (m *Manager) releaseAllForAgent(ctx context.Context, agentID string) {
	m.mu.Lock()
	tasks := make([]string, 0, len(m.agentLeases[agentID]))
	for taskID := range m.agentLeases[agentID] {
		tasks = append(tasks, taskID)
		delete(m.leaseExpiry, taskID)
	}
	delete(m.agentLeases, agentID)
	m.mu.Unlock()

	for _, taskID := range tasks {
		lease, err := m.loadLease(ctx, taskID)
		if err != nil {
			continue
		}
		m.st.Delete(ctx, leaseKeyPrefix+taskID) //nolint:errcheck
		m.bus.Publish(ctx, "lease.released", lease) //nolint:errcheck
	}
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func (m *Manager) checkOwnership(lease *pb.Lease, agentID string, token uint64) error {
	if lease.HolderAgentId != agentID || lease.Token.Value != token {
		return fmt.Errorf("token mismatch: caller is not the current lease holder")
	}
	return nil
}

func (m *Manager) loadLease(ctx context.Context, taskID string) (*pb.Lease, error) {
	data, err := m.st.Get(ctx, leaseKeyPrefix+taskID)
	if err != nil {
		return nil, fmt.Errorf("lease %s not found", taskID)
	}
	var lease pb.Lease
	if err := proto.Unmarshal(data, &lease); err != nil {
		return nil, fmt.Errorf("unmarshal lease %s: %w", taskID, err)
	}
	return &lease, nil
}

func (m *Manager) saveLease(ctx context.Context, lease *pb.Lease) error {
	data, err := proto.Marshal(lease)
	if err != nil {
		return fmt.Errorf("marshal lease %s: %w", lease.TaskId, err)
	}
	return m.st.Set(ctx, leaseKeyPrefix+lease.TaskId, data, 0)
}
