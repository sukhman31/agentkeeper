package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/agentkeeper/daemon/internal/capability"
	"github.com/agentkeeper/daemon/internal/election"
	"github.com/agentkeeper/daemon/internal/entitle"
	"github.com/agentkeeper/daemon/internal/eventbus"
	"github.com/agentkeeper/daemon/internal/lease"
	"github.com/agentkeeper/daemon/internal/observe"
	"github.com/agentkeeper/daemon/internal/registry"
	"github.com/agentkeeper/daemon/internal/server"
	"github.com/agentkeeper/daemon/internal/store"
)

func main() {
	addr        := flag.String("addr", "0.0.0.0:7070", "gRPC listen address")
	metricsAddr := flag.String("metrics-addr", "0.0.0.0:9090", "HTTP address for /healthz and /metrics")
	dataDir     := flag.String("data-dir", "", "directory for JSON persistence files (empty = no persistence)")
	flag.Parse()

	log.SetOutput(os.Stderr)
	log.SetFlags(log.Ltime | log.Lshortfile)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	st  := store.NewMemStore(ctx)
	bus := eventbus.New()
	idx := capability.NewIndex(capability.BagOfWords{})
	reg := registry.New(ctx, st, bus, idx)
	lm  := lease.New(ctx, st, bus)
	el  := election.New(ctx, bus)
	ent := entitle.New()

	if *dataDir != "" {
		if err := os.MkdirAll(*dataDir, 0o755); err != nil {
			log.Fatalf("create data dir: %v", err)
		}
		if err := ent.WithPersistence(filepath.Join(*dataDir, "policies.json")); err != nil {
			log.Fatalf("entitle persistence: %v", err)
		}
		if err := reg.WithPersistence(ctx, filepath.Join(*dataDir, "agents.json")); err != nil {
			log.Fatalf("registry persistence: %v", err)
		}
	}

	go func() {
		err := observe.Serve(ctx, *metricsAddr,
			reg.AliveCount,
			lm.ActiveCount,
			func() []observe.AgentRow {
				agents := reg.LiveAgents(ctx)
				rows := make([]observe.AgentRow, len(agents))
				for i, a := range agents {
					rows[i] = observe.AgentRow{ID: a.ID, Name: a.Name, Status: a.Status}
				}
				return rows
			},
			func() []observe.LeaseRow {
				leases := lm.ActiveLeases()
				rows := make([]observe.LeaseRow, len(leases))
				for i, l := range leases {
					rows[i] = observe.LeaseRow{
						TaskID:    l.TaskID,
						AgentID:   l.HolderAgentID,
						ExpiresIn: observe.FmtDuration(time.Until(l.ExpiresAt)),
					}
				}
				return rows
			},
		)
		if err != nil {
			log.Printf("metrics server: %v", err)
		}
	}()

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
