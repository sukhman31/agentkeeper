package election

import (
	"context"

	pb "github.com/agentkeeper/daemon/gen/agentkeeper/v1"
	"github.com/agentkeeper/daemon/internal/eventbus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Handler is the gRPC service implementation for ElectionService.
type Handler struct {
	pb.UnimplementedElectionServiceServer
	mgr *Manager
	bus *eventbus.Bus
}

func NewHandler(mgr *Manager, bus *eventbus.Bus) *Handler {
	return &Handler{mgr: mgr, bus: bus}
}

func (h *Handler) Campaign(ctx context.Context, req *pb.CampaignRequest) (*pb.CampaignResponse, error) {
	state, err := h.mgr.Campaign(ctx, req.Group, req.AgentId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "campaign: %v", err)
	}
	return &pb.CampaignResponse{State: state}, nil
}

func (h *Handler) Resign(ctx context.Context, req *pb.ResignRequest) (*pb.ResignResponse, error) {
	if err := h.mgr.Resign(ctx, req.Group, req.AgentId); err != nil {
		return nil, status.Errorf(codes.NotFound, "resign: %v", err)
	}
	return &pb.ResignResponse{}, nil
}

func (h *Handler) WatchElection(req *pb.WatchElectionRequest, stream pb.ElectionService_WatchElectionServer) error {
	sub := h.bus.Subscribe(stream.Context(), []string{"leader.changed"})
	for event := range sub.Ch() {
		var state pb.ElectionState
		if err := event.Payload.UnmarshalTo(&state); err != nil {
			continue
		}
		if state.Group != req.Group {
			continue
		}
		if err := stream.Send(event); err != nil {
			return err
		}
	}
	return nil
}
