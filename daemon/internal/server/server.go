package server

import (
	"context"
	"fmt"
	"log"
	"net"

	pb "github.com/agentkeeper/daemon/gen/agentkeeper/v1"
	"github.com/agentkeeper/daemon/internal/eventbus"
	"github.com/agentkeeper/daemon/internal/store"
	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"
)

// Server wraps the gRPC server and holds shared infrastructure.
type Server struct {
	grpc  *grpc.Server
	store store.Store
	bus   *eventbus.Bus
}

// New creates a gRPC server with all four services registered.
// Watch is the only RPC with a real implementation at this phase —
// the rest still return UNIMPLEMENTED until phases 4-8.
func New(st store.Store, bus *eventbus.Bus) *Server {
	g := grpc.NewServer()

	pb.RegisterRegistryServiceServer(g, &registryStub{bus: bus})
	pb.RegisterLeaseServiceServer(g, &leaseStub{})
	pb.RegisterElectionServiceServer(g, &electionStub{})
	pb.RegisterEntitlementsServiceServer(g, &entitlementsStub{})

	reflection.Register(g)

	return &Server{grpc: g, store: st, bus: bus}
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

// ── Registry stub ─────────────────────────────────────────────────────────────

type registryStub struct {
	pb.UnimplementedRegistryServiceServer
	bus *eventbus.Bus
}

// Watch is the first live RPC. It subscribes to the Event Bus for the
// requested topic prefixes and streams events to the client until they
// disconnect. The subscription is cleaned up automatically when the
// stream context is cancelled.
func (h *registryStub) Watch(req *pb.WatchRequest, stream pb.RegistryService_WatchServer) error {
	sub := h.bus.Subscribe(stream.Context(), req.Topics)
	for event := range sub.Ch() {
		if err := stream.Send(event); err != nil {
			return err
		}
	}
	return nil
}

// ── Remaining stubs (replaced in phases 4-8) ─────────────────────────────────

type leaseStub struct {
	pb.UnimplementedLeaseServiceServer
}

type electionStub struct {
	pb.UnimplementedElectionServiceServer
}

type entitlementsStub struct {
	pb.UnimplementedEntitlementsServiceServer
}
