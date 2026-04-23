package server

import (
	"context"
	"fmt"
	"log"
	"net"

	pb "github.com/agentkeeper/daemon/gen/agentkeeper/v1"
	"github.com/agentkeeper/daemon/internal/eventbus"
	"github.com/agentkeeper/daemon/internal/observe"
	"github.com/agentkeeper/daemon/internal/store"
	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"
)

// Handlers holds the service implementations to register with the gRPC server.
// Fields left nil fall back to the built-in Unimplemented stub, which returns
// UNIMPLEMENTED for every RPC — the correct signal while a phase is pending.
// Each phase populates one more field without changing New()'s signature.
type Handlers struct {
	Registry     pb.RegistryServiceServer
	Lease        pb.LeaseServiceServer
	Election     pb.ElectionServiceServer
	Entitlements pb.EntitlementsServiceServer
}

// Server wraps the gRPC server and holds shared infrastructure.
type Server struct {
	grpc  *grpc.Server
	store store.Store
	bus   *eventbus.Bus
}

// New creates a gRPC server, registers all four services (falling back to
// stubs for nil handlers), and enables server reflection.
func New(st store.Store, bus *eventbus.Bus, h Handlers) *Server {
	if h.Registry == nil {
		h.Registry = &registryStub{bus: bus}
	}
	if h.Lease == nil {
		h.Lease = &leaseStub{}
	}
	if h.Election == nil {
		h.Election = &electionStub{}
	}
	if h.Entitlements == nil {
		h.Entitlements = &entitlementsStub{}
	}

	g := grpc.NewServer(grpc.UnaryInterceptor(observe.UnaryInterceptor))
	pb.RegisterRegistryServiceServer(g, h.Registry)
	pb.RegisterLeaseServiceServer(g, h.Lease)
	pb.RegisterElectionServiceServer(g, h.Election)
	pb.RegisterEntitlementsServiceServer(g, h.Entitlements)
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

// ── Fallback stubs (used when a handler is not yet implemented) ───────────────

type registryStub struct {
	pb.UnimplementedRegistryServiceServer
	bus *eventbus.Bus
}

func (h *registryStub) Watch(req *pb.WatchRequest, stream pb.RegistryService_WatchServer) error {
	sub := h.bus.Subscribe(stream.Context(), req.Topics)
	for event := range sub.Ch() {
		if err := stream.Send(event); err != nil {
			return err
		}
	}
	return nil
}

type leaseStub struct{ pb.UnimplementedLeaseServiceServer }
type electionStub struct{ pb.UnimplementedElectionServiceServer }
type entitlementsStub struct{ pb.UnimplementedEntitlementsServiceServer }
