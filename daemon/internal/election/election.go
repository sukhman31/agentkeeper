package election

import (
	"context"
	"fmt"
	"sort"
	"sync"

	pb "github.com/agentkeeper/daemon/gen/agentkeeper/v1"
	"github.com/agentkeeper/daemon/internal/eventbus"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Manager handles named leader elections. Each group is an independent election.
// Leadership is determined deterministically: the lexicographically smallest
// agent_id among live candidates wins. This is stable — a new candidate joining
// does not unseat the current leader unless the leader resigns or dies.
type Manager struct {
	bus *eventbus.Bus

	mu     sync.Mutex
	groups map[string]*group // group name → election state
}

type group struct {
	candidates map[string]struct{} // agent_id → present
	state      *pb.ElectionState
}

func New(ctx context.Context, bus *eventbus.Bus) *Manager {
	m := &Manager{
		bus:    bus,
		groups: make(map[string]*group),
	}
	go m.watchAgentDeath(ctx)
	return m
}

// Campaign adds agentID to the candidate set for groupName and returns the
// current ElectionState. Idempotent — calling again while already a candidate
// is a no-op that still returns the current state.
func (m *Manager) Campaign(ctx context.Context, groupName, agentID string) (*pb.ElectionState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	g := m.getOrCreateGroup(groupName)
	if _, already := g.candidates[agentID]; already {
		return g.state, nil
	}

	g.candidates[agentID] = struct{}{}

	// Only trigger re-election if there is no leader yet.
	if g.state.LeaderAgentId == "" {
		m.electLocked(ctx, g)
	}

	return g.state, nil
}

// Resign removes agentID from the candidate set for groupName. If that agent
// was the leader, re-election runs immediately among the remaining candidates.
func (m *Manager) Resign(ctx context.Context, groupName, agentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	g, ok := m.groups[groupName]
	if !ok {
		return fmt.Errorf("group %s not found", groupName)
	}

	wasLeader := g.state.LeaderAgentId == agentID
	delete(g.candidates, agentID)

	if wasLeader {
		g.state.LeaderAgentId = ""
		m.electLocked(ctx, g)
	}

	return nil
}

// GetState returns the current ElectionState for a group, or an empty state
// with no leader if the group has never had a campaign.
func (m *Manager) GetState(groupName string) *pb.ElectionState {
	m.mu.Lock()
	defer m.mu.Unlock()

	if g, ok := m.groups[groupName]; ok {
		return g.state
	}
	return &pb.ElectionState{Group: groupName}
}

// electLocked picks the new leader (lowest agent_id among candidates) and
// publishes a leader.changed event. Must be called with m.mu held.
func (m *Manager) electLocked(ctx context.Context, g *group) {
	if len(g.candidates) == 0 {
		g.state.LeaderAgentId = ""
		g.state.Term++
		g.state.ElectedAt = timestamppb.Now()
		m.bus.Publish(ctx, "leader.changed", g.state) //nolint:errcheck
		return
	}

	ids := make([]string, 0, len(g.candidates))
	for id := range g.candidates {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	newLeader := ids[0]
	if newLeader == g.state.LeaderAgentId {
		return // leader unchanged — no event needed
	}

	g.state.LeaderAgentId = newLeader
	g.state.Term++
	g.state.ElectedAt = timestamppb.Now()
	m.bus.Publish(ctx, "leader.changed", g.state) //nolint:errcheck
}

func (m *Manager) getOrCreateGroup(name string) *group {
	if g, ok := m.groups[name]; ok {
		return g
	}
	g := &group{
		candidates: make(map[string]struct{}),
		state:      &pb.ElectionState{Group: name},
	}
	m.groups[name] = g
	return g
}

// watchAgentDeath subscribes to agent.died events and removes the dead agent
// from all groups it campaigned in, triggering re-election where needed.
func (m *Manager) watchAgentDeath(ctx context.Context) {
	sub := m.bus.Subscribe(ctx, []string{"agent.died"})
	for event := range sub.Ch() {
		var info pb.AgentInfo
		if err := event.Payload.UnmarshalTo(&info); err != nil {
			continue
		}
		m.removeAgentFromAllGroups(ctx, info.AgentId)
	}
}

func (m *Manager) removeAgentFromAllGroups(ctx context.Context, agentID string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, g := range m.groups {
		if _, ok := g.candidates[agentID]; !ok {
			continue
		}
		wasLeader := g.state.LeaderAgentId == agentID
		delete(g.candidates, agentID)
		if wasLeader {
			g.state.LeaderAgentId = ""
			m.electLocked(ctx, g)
		}
	}
}
