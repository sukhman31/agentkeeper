package registry

import (
	"container/heap"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	pb "github.com/agentkeeper/daemon/gen/agentkeeper/v1"
	"github.com/agentkeeper/daemon/internal/capability"
	"github.com/agentkeeper/daemon/internal/eventbus"
	"github.com/agentkeeper/daemon/internal/persist"
	"github.com/agentkeeper/daemon/internal/store"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// agentRecord is the JSON-serialisable form of an agent registration.
type agentRecord struct {
	AgentID      string            `json:"agent_id"`
	Name         string            `json:"name"`
	Description  string            `json:"description"`
	Version      string            `json:"version"`
	Capabilities []capRecord       `json:"capabilities,omitempty"`
	Tools        []string          `json:"tools,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
	RegisteredAt int64             `json:"registered_at"` // unix nano
}

type capRecord struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

const (
	agentKeyPrefix  = "agent:"
	defaultTTL      = 30 * time.Second
	gracePeriodMult = 3 // UNREACHABLE grace period = TTL * gracePeriodMult
)

// heapEntry is one slot in the deadline min-heap.
type heapEntry struct {
	agentID  string
	deadline time.Time
}

// deadlineHeap is a min-heap ordered by deadline, soonest first.
// Uses lazy deletion: stale entries (whose deadline no longer matches
// r.deadlines[agentID]) are silently skipped during sweep.
type deadlineHeap []heapEntry

func (h deadlineHeap) Len() int            { return len(h) }
func (h deadlineHeap) Less(i, j int) bool  { return h[i].deadline.Before(h[j].deadline) }
func (h deadlineHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *deadlineHeap) Push(x any)         { *h = append(*h, x.(heapEntry)) }
func (h *deadlineHeap) Pop() any {
	old := *h
	n := len(old)
	x := old[n-1]
	*h = old[:n-1]
	return x
}

// expiredEntry carries the agent ID and the exact deadline that fired,
// used after releasing the lock to detect concurrent Heartbeat rescues.
type expiredEntry struct {
	id       string
	deadline time.Time
}

// Registry manages the full agent lifecycle: registration, heartbeat
// tracking, status transitions, and event publishing.
type Registry struct {
	st   store.Store
	bus  *eventbus.Bus
	idx  *capability.Index
	file *persist.File[[]agentRecord]

	mu        sync.Mutex
	agentIDs  map[string]struct{}      // set of all currently registered agent IDs
	ttls      map[string]time.Duration // per-agent heartbeat TTL
	deadlines map[string]time.Time     // current expected deadline per agent
	hp        deadlineHeap
}

// New creates a Registry and starts the background sweep goroutine.
func New(ctx context.Context, st store.Store, bus *eventbus.Bus, idx *capability.Index) *Registry {
	r := &Registry{
		st:        st,
		bus:       bus,
		idx:       idx,
		agentIDs:  make(map[string]struct{}),
		ttls:      make(map[string]time.Duration),
		deadlines: make(map[string]time.Time),
	}
	heap.Init(&r.hp)
	go r.sweep(ctx)
	return r
}

// AliveCount returns the number of agents currently being tracked (ALIVE or UNREACHABLE).
func (r *Registry) AliveCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.agentIDs)
}

// AgentSummary is a lightweight snapshot used by the dashboard and task manager.
type AgentSummary struct {
	ID     string
	Name   string
	Status string
	Tools  []string
}

// LiveAgents returns a snapshot of all currently tracked agents.
func (r *Registry) LiveAgents(ctx context.Context) []AgentSummary {
	r.mu.Lock()
	ids := make([]string, 0, len(r.agentIDs))
	for id := range r.agentIDs {
		ids = append(ids, id)
	}
	r.mu.Unlock()

	out := make([]AgentSummary, 0, len(ids))
	for _, id := range ids {
		info, err := r.loadAgent(ctx, id)
		if err != nil {
			continue
		}
		status := "ALIVE"
		if info.Status == pb.AgentStatus_AGENT_STATUS_UNREACHABLE {
			status = "UNREACHABLE"
		}
		out = append(out, AgentSummary{ID: id, Name: info.Card.GetName(), Status: status, Tools: info.Card.GetTools()})
	}
	return out
}

// WithPersistence attaches a JSON file for agent persistence and restores any
// previously saved agents as DEAD (for audit continuity). Call once before use.
func (r *Registry) WithPersistence(ctx context.Context, filePath string) error {
	r.file = persist.NewFile[[]agentRecord](filePath)
	records, err := r.file.Load()
	if err != nil {
		return fmt.Errorf("load agents: %w", err)
	}
	for _, rec := range records {
		info := recordToProto(rec)
		if err := r.saveAgent(ctx, info); err != nil {
			return fmt.Errorf("restore agent %s: %w", rec.AgentID, err)
		}
	}
	return nil
}

func (r *Registry) flushAgents() {
	if r.file == nil {
		return
	}
	r.mu.Lock()
	ids := make([]string, 0, len(r.agentIDs))
	for id := range r.agentIDs {
		ids = append(ids, id)
	}
	r.mu.Unlock()

	// We need to load each agent's card from the store to build the record.
	// Use a background context since this is called outside request scope.
	ctx := context.Background()
	records := make([]agentRecord, 0, len(ids))
	for _, id := range ids {
		info, err := r.loadAgent(ctx, id)
		if err != nil {
			continue
		}
		records = append(records, protoToRecord(info))
	}
	r.file.Save(records) //nolint:errcheck
}

func protoToRecord(info *pb.AgentInfo) agentRecord {
	rec := agentRecord{
		AgentID:      info.AgentId,
		Name:         info.Card.GetName(),
		Description:  info.Card.GetDescription(),
		Version:      info.Card.GetVersion(),
		Tools:        info.Card.GetTools(),
		Metadata:     info.Card.GetMetadata(),
		RegisteredAt: info.RegisteredAt.AsTime().UnixNano(),
	}
	for _, c := range info.Card.GetCapabilities() {
		rec.Capabilities = append(rec.Capabilities, capRecord{Name: c.Name, Description: c.Description})
	}
	return rec
}

func recordToProto(rec agentRecord) *pb.AgentInfo {
	caps := make([]*pb.Capability, 0, len(rec.Capabilities))
	for _, c := range rec.Capabilities {
		caps = append(caps, &pb.Capability{Name: c.Name, Description: c.Description})
	}
	registeredAt := time.Unix(0, rec.RegisteredAt)
	return &pb.AgentInfo{
		AgentId: rec.AgentID,
		Card: &pb.AgentCard{
			Name:         rec.Name,
			Description:  rec.Description,
			Version:      rec.Version,
			Capabilities: caps,
			Tools:        rec.Tools,
			Metadata:     rec.Metadata,
		},
		Status:          pb.AgentStatus_AGENT_STATUS_DEAD,
		RegisteredAt:    timestamppb.New(registeredAt),
		LastHeartbeatAt: timestamppb.New(registeredAt),
	}
}

// Register stores a new agent and begins tracking its heartbeat deadline.
func (r *Registry) Register(ctx context.Context, card *pb.AgentCard, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = defaultTTL
	}

	id := newID()
	now := time.Now()
	info := &pb.AgentInfo{
		AgentId:         id,
		Card:            card,
		Status:          pb.AgentStatus_AGENT_STATUS_ALIVE,
		RegisteredAt:    timestamppb.New(now),
		LastHeartbeatAt: timestamppb.New(now),
	}

	if err := r.saveAgent(ctx, info); err != nil {
		return "", err
	}

	r.idx.Add(id, embeddingText(card))

	deadline := now.Add(ttl)
	r.mu.Lock()
	r.agentIDs[id] = struct{}{}
	r.ttls[id] = ttl
	r.deadlines[id] = deadline
	heap.Push(&r.hp, heapEntry{agentID: id, deadline: deadline})
	r.mu.Unlock()

	r.bus.Publish(ctx, "agent.registered", info) //nolint:errcheck
	r.flushAgents()
	return id, nil
}

// Heartbeat resets the agent's deadline. If the agent was UNREACHABLE it is
// moved back to ALIVE — a heartbeat is proof the agent is still running.
func (r *Registry) Heartbeat(ctx context.Context, agentID string) error {
	info, err := r.loadAgent(ctx, agentID)
	if err != nil {
		return err
	}
	if info.Status == pb.AgentStatus_AGENT_STATUS_DEAD {
		return fmt.Errorf("agent %s is dead and cannot heartbeat", agentID)
	}

	now := time.Now()
	info.LastHeartbeatAt = timestamppb.New(now)
	if info.Status == pb.AgentStatus_AGENT_STATUS_UNREACHABLE {
		info.Status = pb.AgentStatus_AGENT_STATUS_ALIVE
	}
	if err := r.saveAgent(ctx, info); err != nil {
		return err
	}

	r.mu.Lock()
	ttl, ok := r.ttls[agentID]
	if ok {
		newDeadline := now.Add(ttl)
		r.deadlines[agentID] = newDeadline
		// Push a fresh entry; the old one becomes stale and is skipped by sweep.
		heap.Push(&r.hp, heapEntry{agentID: agentID, deadline: newDeadline})
	}
	r.mu.Unlock()

	return nil
}

// Deregister immediately marks the agent DEAD, bypassing the grace period.
func (r *Registry) Deregister(ctx context.Context, agentID string) error {
	info, err := r.loadAgent(ctx, agentID)
	if err != nil {
		return err
	}

	info.Status = pb.AgentStatus_AGENT_STATUS_DEAD
	if err := r.saveAgent(ctx, info); err != nil {
		return err
	}

	r.idx.Remove(agentID)

	r.mu.Lock()
	delete(r.agentIDs, agentID)
	delete(r.ttls, agentID)
	delete(r.deadlines, agentID)
	r.mu.Unlock()

	r.bus.Publish(ctx, "agent.died", info) //nolint:errcheck
	return nil
}

// GetAgent returns the full AgentInfo for any agent regardless of status.
func (r *Registry) GetAgent(ctx context.Context, agentID string) (*pb.AgentInfo, error) {
	return r.loadAgent(ctx, agentID)
}

// Find returns ALIVE agents filtered by tools and ranked by semantic similarity
// to query. If query is empty, order is unspecified. Results are capped at limit.
func (r *Registry) Find(ctx context.Context, query string, tools []string, limit int) ([]*pb.AgentInfo, error) {
	if limit <= 0 {
		limit = 10
	}

	r.mu.Lock()
	ids := make([]string, 0, len(r.agentIDs))
	for id := range r.agentIDs {
		ids = append(ids, id)
	}
	r.mu.Unlock()

	// Load all ALIVE agents that pass the tools hard-filter.
	infoByID := make(map[string]*pb.AgentInfo, len(ids))
	var candidates []string
	for _, id := range ids {
		info, err := r.loadAgent(ctx, id)
		if err != nil || info.Status != pb.AgentStatus_AGENT_STATUS_ALIVE {
			continue
		}
		if !hasAllTools(info.Card, tools) {
			continue
		}
		infoByID[id] = info
		candidates = append(candidates, id)
	}

	// If a query was provided, rank candidates by semantic similarity.
	if query != "" {
		ranked := r.idx.Rank(query, candidates)
		results := make([]*pb.AgentInfo, 0, limit)
		for _, sa := range ranked {
			if len(results) >= limit {
				break
			}
			results = append(results, infoByID[sa.AgentID])
		}
		return results, nil
	}

	// No query — return unranked up to limit.
	results := make([]*pb.AgentInfo, 0, limit)
	for _, id := range candidates {
		if len(results) >= limit {
			break
		}
		results = append(results, infoByID[id])
	}
	return results, nil
}

// sweep ticks every 500ms and processes agents whose deadlines have elapsed.
func (r *Registry) sweep(ctx context.Context) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.checkExpired(ctx)
		}
	}
}

// checkExpired collects agents whose deadline has passed (under lock), then
// processes each transition outside the lock to avoid holding it during
// store and bus operations.
func (r *Registry) checkExpired(ctx context.Context) {
	now := time.Now()

	r.mu.Lock()
	var expired []expiredEntry
	for r.hp.Len() > 0 {
		top := r.hp[0]
		if top.deadline.After(now) {
			break
		}
		heap.Pop(&r.hp)

		// Lazy deletion: skip if this entry is no longer the current deadline.
		current, ok := r.deadlines[top.agentID]
		if !ok || !current.Equal(top.deadline) {
			continue
		}
		// Remove from deadlines now. Heartbeat will re-add it if the agent
		// sends a heartbeat before we process this entry below.
		delete(r.deadlines, top.agentID)
		expired = append(expired, expiredEntry{id: top.agentID, deadline: top.deadline})
	}
	r.mu.Unlock()

	for _, e := range expired {
		info, err := r.loadAgent(ctx, e.id)
		if err != nil {
			continue
		}

		// If the agent heartbeated after the deadline that just fired, a
		// concurrent Heartbeat call already rescued it and pushed a new
		// deadline. Nothing to do.
		if info.LastHeartbeatAt.AsTime().After(e.deadline) {
			continue
		}

		r.mu.Lock()
		ttl := r.ttls[e.id]
		r.mu.Unlock()

		switch info.Status {
		case pb.AgentStatus_AGENT_STATUS_ALIVE:
			info.Status = pb.AgentStatus_AGENT_STATUS_UNREACHABLE
			r.saveAgent(ctx, info)                                     //nolint:errcheck
			r.bus.Publish(ctx, "agent.unreachable", info)              //nolint:errcheck

			newDeadline := now.Add(ttl * gracePeriodMult)
			r.mu.Lock()
			r.deadlines[e.id] = newDeadline
			heap.Push(&r.hp, heapEntry{agentID: e.id, deadline: newDeadline})
			r.mu.Unlock()

		case pb.AgentStatus_AGENT_STATUS_UNREACHABLE:
			info.Status = pb.AgentStatus_AGENT_STATUS_DEAD
			r.saveAgent(ctx, info)                        //nolint:errcheck
			r.bus.Publish(ctx, "agent.died", info)        //nolint:errcheck
			r.idx.Remove(e.id)

			r.mu.Lock()
			delete(r.agentIDs, e.id)
			delete(r.ttls, e.id)
			r.mu.Unlock()
		}
	}
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func (r *Registry) loadAgent(ctx context.Context, id string) (*pb.AgentInfo, error) {
	data, err := r.st.Get(ctx, agentKeyPrefix+id)
	if err != nil {
		return nil, fmt.Errorf("agent %s not found", id)
	}
	var info pb.AgentInfo
	if err := proto.Unmarshal(data, &info); err != nil {
		return nil, fmt.Errorf("unmarshal agent %s: %w", id, err)
	}
	return &info, nil
}

func (r *Registry) saveAgent(ctx context.Context, info *pb.AgentInfo) error {
	data, err := proto.Marshal(info)
	if err != nil {
		return fmt.Errorf("marshal agent %s: %w", info.AgentId, err)
	}
	return r.st.Set(ctx, agentKeyPrefix+info.AgentId, data, 0)
}

func hasAllTools(card *pb.AgentCard, required []string) bool {
	if len(required) == 0 {
		return true
	}
	toolSet := make(map[string]struct{}, len(card.Tools))
	for _, t := range card.Tools {
		toolSet[t] = struct{}{}
	}
	for _, t := range required {
		if _, ok := toolSet[t]; !ok {
			return false
		}
	}
	return true
}

// embeddingText concatenates the description and tool names into a single
// string for indexing. This gives the embedder signal on both semantic intent
// (description) and hard capabilities (tools).
func embeddingText(card *pb.AgentCard) string {
	return card.Description + " " + strings.Join(card.Tools, " ")
}

func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return hex.EncodeToString(b)
}
