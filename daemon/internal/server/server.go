package server

import (
	"context"
	"fmt"
	"log"
	"net"

	pb "github.com/agentkeeper/daemon/gen/agentkeeper/v1"
	"github.com/agentkeeper/daemon/internal/observe"
	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"
)

// Handlers holds the service implementations registered with the gRPC server.
type Handlers struct {
	Registry     pb.RegistryServiceServer
	Lease        pb.LeaseServiceServer
	Election     pb.ElectionServiceServer
	Entitlements pb.EntitlementsServiceServer
	Task         pb.TaskServiceServer
}

// Server wraps the gRPC server.
type Server struct {
	grpc *grpc.Server
}

// New creates a gRPC server and registers all five services.
func New(h Handlers) *Server {
	g := grpc.NewServer(grpc.UnaryInterceptor(observe.UnaryInterceptor))
	pb.RegisterRegistryServiceServer(g, h.Registry)
	pb.RegisterLeaseServiceServer(g, h.Lease)
	pb.RegisterElectionServiceServer(g, h.Election)
	pb.RegisterEntitlementsServiceServer(g, h.Entitlements)
	pb.RegisterTaskServiceServer(g, h.Task)
	reflection.Register(g)
	return &Server{grpc: g}
}

// Serve starts listening on addr and blocks until ctx is cancelled.
func (s *Server) Serve(ctx context.Context, addr string) error {
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}
	go func() {
		<-ctx.Done()
		s.grpc.GracefulStop()
	}()
	log.Printf("agentkeeper listening on %s", addr)
	return s.grpc.Serve(lis)
}
