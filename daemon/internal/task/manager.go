package task

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	pb "github.com/agentkeeper/daemon/gen/agentkeeper/v1"
	"github.com/agentkeeper/daemon/internal/eventbus"
	"github.com/agentkeeper/daemon/internal/lease"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const defaultLeaseTTL = 60 * time.Second

// Manager is the in-memory task queue.
type Manager struct {
	lm       *lease.Manager
	bus      *eventbus.Bus
	getTools func(agentID string) []string // looks up agent's registered tools

	mu          sync.Mutex
	cond        *sync.Cond
	tasks       map[string]*pb.Task  // task_id → task
	leaseTokens map[string]uint64    // task_id → fencing token acquired on Claim
}

// New creates a Manager and subscribes to lease.expired and agent.died
// so claimed tasks are automatically requeued when something goes wrong.
func New(ctx context.Context, lm *lease.Manager, bus *eventbus.Bus, getTools func(string) []string) *Manager {
	m := &Manager{
		lm:          lm,
		bus:         bus,
		getTools:    getTools,
		tasks:       make(map[string]*pb.Task),
		leaseTokens: make(map[string]uint64),
	}
	m.cond = sync.NewCond(&m.mu)
	go m.watchRequeue(ctx)
	return m
}

// Create enqueues a new task in PENDING state.
func (m *Manager) Create(typ string, input []byte, requiredTools []string, maxRetries, ttlSeconds uint32) (*pb.Task, error) {
	id := newID()
	now := timestamppb.Now()
	task := &pb.Task{
		Id:            id,
		Type:          typ,
		Input:         input,
		Status:        pb.TaskStatus_TASK_STATUS_PENDING,
		RequiredTools: requiredTools,
		MaxRetries:    maxRetries,
		CreatedAt:     now,
	}
	m.mu.Lock()
	m.tasks[id] = task
	m.cond.Broadcast()
	m.mu.Unlock()
	return task, nil
}

// Claim blocks until a PENDING task whose required_tools ⊆ agentTools is
// available, then moves it to CLAIMED and acquires a lease. Unblocks when
// ctx is cancelled.
func (m *Manager) Claim(ctx context.Context, agentID string, ttlSeconds uint32) (*pb.Task, error) {
	ttl := time.Duration(ttlSeconds) * time.Second
	if ttl <= 0 {
		ttl = defaultLeaseTTL
	}

	agentTools := m.getTools(agentID)

	// Wake up the cond when ctx is cancelled so the loop can exit.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-ctx.Done()
		m.cond.Broadcast()
	}()

	m.mu.Lock()
	defer m.mu.Unlock()

	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if t := m.findPending(agentTools); t != nil {
			t.Status = pb.TaskStatus_TASK_STATUS_CLAIMED
			t.ClaimedByAgentId = agentID
			t.ClaimedAt = timestamppb.Now()
			// Acquire lease outside the lock to avoid deadlock with lease manager.
			m.mu.Unlock()
			l, _, _ := m.lm.Acquire(ctx, t.Id, agentID, ttl)
			m.mu.Lock()
			if l != nil {
				m.leaseTokens[t.Id] = l.Token.Value
			}
			return t, nil
		}
		m.cond.Wait()
	}
}

// Complete marks the task COMPLETED and stores the output.
func (m *Manager) Complete(taskID, agentID string, output []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.getClaimedBy(taskID, agentID)
	if err != nil {
		return err
	}
	t.Status = pb.TaskStatus_TASK_STATUS_COMPLETED
	t.Output = output
	t.CompletedAt = timestamppb.Now()
	token := m.leaseTokens[taskID]
	delete(m.leaseTokens, taskID)
	m.mu.Unlock()
	m.lm.Release(context.Background(), taskID, agentID, token) //nolint:errcheck
	m.mu.Lock()
	return nil
}

// Fail records a failure. Requeues to PENDING if retries remain, else DEAD.
func (m *Manager) Fail(taskID, agentID, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.getClaimedBy(taskID, agentID)
	if err != nil {
		return err
	}
	t.RetryCount++
	t.FailureReason = reason
	token := m.leaseTokens[taskID]
	delete(m.leaseTokens, taskID)
	m.mu.Unlock()
	m.lm.Release(context.Background(), taskID, agentID, token) //nolint:errcheck
	m.mu.Lock()
	if t.RetryCount > t.MaxRetries {
		t.Status = pb.TaskStatus_TASK_STATUS_DEAD
	} else {
		t.Status = pb.TaskStatus_TASK_STATUS_PENDING
		t.ClaimedByAgentId = ""
		t.ClaimedAt = nil
		m.cond.Broadcast()
	}
	return nil
}

// Get returns a task by ID.
func (m *Manager) Get(taskID string) (*pb.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok {
		return nil, fmt.Errorf("task %s not found", taskID)
	}
	return t, nil
}

// List returns all tasks, optionally filtered by status (UNSPECIFIED = all).
func (m *Manager) List(status pb.TaskStatus) []*pb.Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*pb.Task, 0, len(m.tasks))
	for _, t := range m.tasks {
		if status == pb.TaskStatus_TASK_STATUS_UNSPECIFIED || t.Status == status {
			out = append(out, t)
		}
	}
	return out
}

// TaskSummary is a lightweight snapshot used by the dashboard.
type TaskSummary struct {
	ID     string
	Type   string
	Status string
	Agent  string
}

// LiveTasks returns a snapshot of all tasks for the dashboard.
func (m *Manager) LiveTasks() []TaskSummary {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]TaskSummary, 0, len(m.tasks))
	for _, t := range m.tasks {
		out = append(out, TaskSummary{
			ID:     t.Id,
			Type:   t.Type,
			Status: statusLabel(t.Status),
			Agent:  t.ClaimedByAgentId,
		})
	}
	return out
}

// ── internal helpers ─────────────────────────────────────────────────────────

func (m *Manager) findPending(agentTools []string) *pb.Task {
	toolSet := make(map[string]struct{}, len(agentTools))
	for _, t := range agentTools {
		toolSet[t] = struct{}{}
	}
	for _, t := range m.tasks {
		if t.Status != pb.TaskStatus_TASK_STATUS_PENDING {
			continue
		}
		if hasAllTools(toolSet, t.RequiredTools) {
			return t
		}
	}
	return nil
}

func hasAllTools(agentTools map[string]struct{}, required []string) bool {
	for _, tool := range required {
		if _, ok := agentTools[tool]; !ok {
			return false
		}
	}
	return true
}

func (m *Manager) getClaimedBy(taskID, agentID string) (*pb.Task, error) {
	t, ok := m.tasks[taskID]
	if !ok {
		return nil, fmt.Errorf("task %s not found", taskID)
	}
	if t.Status != pb.TaskStatus_TASK_STATUS_CLAIMED {
		return nil, fmt.Errorf("task %s is not claimed", taskID)
	}
	if t.ClaimedByAgentId != agentID {
		return nil, fmt.Errorf("task %s is not held by agent %s", taskID, agentID)
	}
	return t, nil
}

// watchRequeue subscribes to lease.expired and agent.died and requeues any
// claimed tasks that belong to the affected agent or lease.
func (m *Manager) watchRequeue(ctx context.Context) {
	sub := m.bus.Subscribe(ctx, []string{"lease.expired", "agent.died"})
	for event := range sub.Ch() {
		switch event.Topic {
		case "lease.expired":
			var l pb.Lease
			if event.Payload != nil {
				event.Payload.UnmarshalTo(&l) //nolint:errcheck
			}
			m.requeueByTask(l.TaskId)
		case "agent.died":
			var info pb.AgentInfo
			if event.Payload != nil {
				event.Payload.UnmarshalTo(&info) //nolint:errcheck
			}
			if info.AgentId != "" {
				m.requeueByAgent(info.AgentId)
			}
		}
	}
}

func (m *Manager) requeueByTask(taskID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok || t.Status != pb.TaskStatus_TASK_STATUS_CLAIMED {
		return
	}
	t.Status = pb.TaskStatus_TASK_STATUS_PENDING
	t.ClaimedByAgentId = ""
	t.ClaimedAt = nil
	m.cond.Broadcast()
}

func (m *Manager) requeueByAgent(agentID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	requeued := false
	for _, t := range m.tasks {
		if t.Status == pb.TaskStatus_TASK_STATUS_CLAIMED && t.ClaimedByAgentId == agentID {
			t.Status = pb.TaskStatus_TASK_STATUS_PENDING
			t.ClaimedByAgentId = ""
			t.ClaimedAt = nil
			requeued = true
		}
	}
	if requeued {
		m.cond.Broadcast()
	}
}

func statusLabel(s pb.TaskStatus) string {
	switch s {
	case pb.TaskStatus_TASK_STATUS_PENDING:
		return "PENDING"
	case pb.TaskStatus_TASK_STATUS_CLAIMED:
		return "CLAIMED"
	case pb.TaskStatus_TASK_STATUS_COMPLETED:
		return "COMPLETED"
	case pb.TaskStatus_TASK_STATUS_FAILED:
		return "FAILED"
	case pb.TaskStatus_TASK_STATUS_DEAD:
		return "DEAD"
	default:
		return "UNKNOWN"
	}
}

func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return hex.EncodeToString(b)
}
