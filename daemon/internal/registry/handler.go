package registry

import (
	"context"
	"time"

	pb "github.com/agentkeeper/daemon/gen/agentkeeper/v1"
	"github.com/agentkeeper/daemon/internal/eventbus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Handler is the gRPC service implementation for RegistryService.
// It is a thin layer: it translates proto requests into Registry calls
// and maps errors to the appropriate gRPC status codes.
// All business logic lives in Registry.
type Handler struct {
	pb.UnimplementedRegistryServiceServer
	reg *Registry
	bus *eventbus.Bus
}

func NewHandler(reg *Registry, bus *eventbus.Bus) *Handler {
	return &Handler{reg: reg, bus: bus}
}

func (h *Handler) Register(ctx context.Context, req *pb.RegisterRequest) (*pb.RegisterResponse, error) {
	id, err := h.reg.Register(ctx, req.Card, time.Duration(req.TtlSeconds)*time.Second)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "register: %v", err)
	}
	return &pb.RegisterResponse{AgentId: id}, nil
}

func (h *Handler) Heartbeat(ctx context.Context, req *pb.HeartbeatRequest) (*pb.HeartbeatResponse, error) {
	if err := h.reg.Heartbeat(ctx, req.AgentId); err != nil {
		return nil, status.Errorf(codes.NotFound, "%v", err)
	}
	return &pb.HeartbeatResponse{}, nil
}

func (h *Handler) Deregister(ctx context.Context, req *pb.DeregisterRequest) (*pb.DeregisterResponse, error) {
	if err := h.reg.Deregister(ctx, req.AgentId); err != nil {
		return nil, status.Errorf(codes.NotFound, "%v", err)
	}
	return &pb.DeregisterResponse{}, nil
}

func (h *Handler) GetAgent(ctx context.Context, req *pb.GetAgentRequest) (*pb.GetAgentResponse, error) {
	info, err := h.reg.GetAgent(ctx, req.AgentId)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "%v", err)
	}
	return &pb.GetAgentResponse{Agent: info}, nil
}

func (h *Handler) Find(ctx context.Context, req *pb.FindRequest) (*pb.FindResponse, error) {
	agents, err := h.reg.Find(ctx, req.Query, req.Tools, int(req.Limit))
	if err != nil {
		return nil, status.Errorf(codes.Internal, "find: %v", err)
	}
	return &pb.FindResponse{Agents: agents}, nil
}

// Watch bridges the Event Bus onto the gRPC server-streaming connection.
// It subscribes for the requested topic prefixes and forwards every event
// to the client until they disconnect (stream context cancelled).
func (h *Handler) Watch(req *pb.WatchRequest, stream pb.RegistryService_WatchServer) error {
	sub := h.bus.Subscribe(stream.Context(), req.Topics)
	for event := range sub.Ch() {
		if err := stream.Send(event); err != nil {
			return err
		}
	}
	return nil
}
