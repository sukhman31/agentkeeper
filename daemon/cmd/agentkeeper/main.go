package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/agentkeeper/daemon/internal/capability"
	"github.com/agentkeeper/daemon/internal/election"
	"github.com/agentkeeper/daemon/internal/entitle"
	"github.com/agentkeeper/daemon/internal/eventbus"
	"github.com/agentkeeper/daemon/internal/lease"
	"github.com/agentkeeper/daemon/internal/registry"
	"github.com/agentkeeper/daemon/internal/server"
	"github.com/agentkeeper/daemon/internal/store"
)

func main() {
	addr := flag.String("addr", "0.0.0.0:7070", "gRPC listen address")
	flag.Parse()

	log.SetOutput(os.Stderr)
	log.SetFlags(log.Ltime | log.Lshortfile)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	st := store.NewMemStore(ctx)
	bus := eventbus.New()
	idx := capability.NewIndex(capability.BagOfWords{})
	reg := registry.New(ctx, st, bus, idx)
	lm := lease.New(ctx, st, bus)
	el := election.New(ctx, bus)
	ent := entitle.New()

	srv := server.New(st, bus, server.Handlers{
		Registry:     registry.NewHandler(reg, bus),
		Lease:        lease.NewHandler(lm),
		Election:     election.NewHandler(el, bus),
		Entitlements: entitle.NewHandler(ent),
	})

	if err := srv.Serve(ctx, *addr); err != nil {
		log.Fatal(err)
	}
}
