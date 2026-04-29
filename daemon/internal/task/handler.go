package task

import (
	"context"

	pb "github.com/agentkeeper/daemon/gen/agentkeeper/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Handler is the gRPC service implementation for TaskService.
type Handler struct {
	pb.UnimplementedTaskServiceServer
	mgr *Manager
}

func NewHandler(mgr *Manager) *Handler {
	return &Handler{mgr: mgr}
}

func (h *Handler) CreateTask(ctx context.Context, req *pb.CreateTaskRequest) (*pb.CreateTaskResponse, error) {
	t, err := h.mgr.Create(req.Type, req.Input, req.RequiredTools, req.MaxRetries, req.TtlSeconds)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "create task: %v", err)
	}
	return &pb.CreateTaskResponse{Task: proto.Clone(t).(*pb.Task)}, nil
}

func (h *Handler) ClaimTask(ctx context.Context, req *pb.ClaimTaskRequest) (*pb.ClaimTaskResponse, error) {
	if req.AgentId == "" {
		return nil, status.Error(codes.InvalidArgument, "agent_id is required")
	}
	t, err := h.mgr.Claim(ctx, req.AgentId, 0)
	if err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		return nil, status.Errorf(codes.Internal, "claim task: %v", err)
	}
	return &pb.ClaimTaskResponse{Task: proto.Clone(t).(*pb.Task)}, nil
}

func (h *Handler) CompleteTask(ctx context.Context, req *pb.CompleteTaskRequest) (*pb.CompleteTaskResponse, error) {
	if err := h.mgr.Complete(req.TaskId, req.AgentId, req.Output); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "%v", err)
	}
	return &pb.CompleteTaskResponse{}, nil
}

func (h *Handler) FailTask(ctx context.Context, req *pb.FailTaskRequest) (*pb.FailTaskResponse, error) {
	if err := h.mgr.Fail(req.TaskId, req.AgentId, req.Reason); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "%v", err)
	}
	return &pb.FailTaskResponse{}, nil
}

func (h *Handler) GetTask(ctx context.Context, req *pb.GetTaskRequest) (*pb.GetTaskResponse, error) {
	t, err := h.mgr.Get(req.TaskId)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "%v", err)
	}
	return &pb.GetTaskResponse{Task: proto.Clone(t).(*pb.Task)}, nil
}

func (h *Handler) ListTasks(ctx context.Context, req *pb.ListTasksRequest) (*pb.ListTasksResponse, error) {
	tasks := h.mgr.List(req.Status)
	cloned := make([]*pb.Task, len(tasks))
	for i, t := range tasks {
		cloned[i] = proto.Clone(t).(*pb.Task)
	}
	return &pb.ListTasksResponse{Tasks: cloned}, nil
}
