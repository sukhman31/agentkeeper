package server

import (
	"context"
	"fmt"
	"log"
	"net"

	pb "github.com/agentkeeper/daemon/gen/agentkeeper/v1"
	"github.com/agentkeeper/daemon/internal/store"
	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"
)

// Server wraps the gRPC server and holds the shared store.
// Each subsystem implementation (phases 4-8) receives the store via its
// own constructor and registers itself by calling the appropriate Register*
// method before Serve is called.
type Server struct {
	grpc  *grpc.Server
	store store.Store
}

// New creates a gRPC server with all four service stubs registered.
// Until phases 4-8 replace these stubs, every RPC returns UNIMPLEMENTED —
// which is the correct signal that the server is reachable but not yet built.
// Server reflection is enabled so grpcurl works without the proto file.
func New(st store.Store) *Server {
	g := grpc.NewServer()

	pb.RegisterRegistryServiceServer(g, &registryStub{})
	pb.RegisterLeaseServiceServer(g, &leaseStub{})
	pb.RegisterElectionServiceServer(g, &electionStub{})
	pb.RegisterEntitlementsServiceServer(g, &entitlementsStub{})

	reflection.Register(g)

	return &Server{grpc: g, store: st}
}

// Serve starts listening on addr and blocks until ctx is cancelled, at which
// point it drains in-flight RPCs and shuts down cleanly.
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

// ── Service stubs ─────────────────────────────────────────────────────────────
// These embed the generated Unimplemented* types so every RPC returns
// UNIMPLEMENTED by default. Phases 4-8 replace these with real handlers.

type registryStub struct {
	pb.UnimplementedRegistryServiceServer
}

type leaseStub struct {
	pb.UnimplementedLeaseServiceServer
}

type electionStub struct {
	pb.UnimplementedElectionServiceServer
}

type entitlementsStub struct {
	pb.UnimplementedEntitlementsServiceServer
}
