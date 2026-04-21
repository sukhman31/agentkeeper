package lease

import (
	"context"
	"time"

	pb "github.com/agentkeeper/daemon/gen/agentkeeper/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Handler is the gRPC service implementation for LeaseService.
// All business logic lives in Manager — this layer only translates
// proto requests/responses and maps errors to gRPC status codes.
type Handler struct {
	pb.UnimplementedLeaseServiceServer
	mgr *Manager
}

func NewHandler(mgr *Manager) *Handler {
	return &Handler{mgr: mgr}
}

func (h *Handler) AcquireLease(ctx context.Context, req *pb.AcquireLeaseRequest) (*pb.AcquireLeaseResponse, error) {
	ttl := time.Duration(req.TtlSeconds) * time.Second
	lease, acquired, err := h.mgr.Acquire(ctx, req.TaskId, req.AgentId, ttl)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "acquire: %v", err)
	}
	return &pb.AcquireLeaseResponse{Lease: lease, Acquired: acquired}, nil
}

func (h *Handler) RenewLease(ctx context.Context, req *pb.RenewLeaseRequest) (*pb.RenewLeaseResponse, error) {
	ttl := time.Duration(req.TtlSeconds) * time.Second
	lease, err := h.mgr.Renew(ctx, req.TaskId, req.AgentId, req.Token.Value, ttl)
	if err != nil {
		return nil, status.Errorf(codes.PermissionDenied, "renew: %v", err)
	}
	return &pb.RenewLeaseResponse{Lease: lease}, nil
}

func (h *Handler) ReleaseLease(ctx context.Context, req *pb.ReleaseLeaseRequest) (*pb.ReleaseLeaseResponse, error) {
	if err := h.mgr.Release(ctx, req.TaskId, req.AgentId, req.Token.Value); err != nil {
		return nil, status.Errorf(codes.PermissionDenied, "release: %v", err)
	}
	return &pb.ReleaseLeaseResponse{}, nil
}
