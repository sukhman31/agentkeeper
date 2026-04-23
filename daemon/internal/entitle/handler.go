package entitle

import (
	"context"

	pb "github.com/agentkeeper/daemon/gen/agentkeeper/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Handler is the gRPC service implementation for EntitlementsService.
type Handler struct {
	pb.UnimplementedEntitlementsServiceServer
	eng *Engine
}

func NewHandler(eng *Engine) *Handler {
	return &Handler{eng: eng}
}

func (h *Handler) SetPolicy(ctx context.Context, req *pb.SetPolicyRequest) (*pb.SetPolicyResponse, error) {
	if req.Policy == nil {
		return nil, status.Error(codes.InvalidArgument, "policy is required")
	}
	if req.Policy.Id == "" {
		return nil, status.Error(codes.InvalidArgument, "policy.id is required")
	}
	h.eng.Set(req.Policy)
	return &pb.SetPolicyResponse{Policy: req.Policy}, nil
}

func (h *Handler) DeletePolicy(ctx context.Context, req *pb.DeletePolicyRequest) (*pb.DeletePolicyResponse, error) {
	if !h.eng.Delete(req.Id) {
		return nil, status.Errorf(codes.NotFound, "policy %q not found", req.Id)
	}
	return &pb.DeletePolicyResponse{}, nil
}

func (h *Handler) ListPolicies(ctx context.Context, req *pb.ListPoliciesRequest) (*pb.ListPoliciesResponse, error) {
	return &pb.ListPoliciesResponse{Policies: h.eng.List(req.SubjectPrefix)}, nil
}

func (h *Handler) CheckPolicy(ctx context.Context, req *pb.CheckPolicyRequest) (*pb.CheckPolicyResponse, error) {
	result := h.eng.Check(req.Subject, req.Action, req.Resource)
	return &pb.CheckPolicyResponse{
		Allowed: result.Allowed,
		Reason:  result.Reason,
	}, nil
}
