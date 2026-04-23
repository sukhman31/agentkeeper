package observe

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// RPCCounter is a Prometheus counter vec that tracks gRPC calls by method.
// The gRPC interceptor increments it on every unary RPC.
var RPCCounter = prometheus.NewCounterVec(
	prometheus.CounterOpts{
		Name: "agentkeeper_rpc_total",
		Help: "Total gRPC requests served, labelled by method.",
	},
	[]string{"method"},
)

// collector is a custom Prometheus Collector that reads live state via
// closures so the observe package stays free of import cycles.
type collector struct {
	agentsAlive  func() int
	leasesActive func() int

	descAgents prometheus.Desc
	descLeases prometheus.Desc
}

func (c *collector) Describe(ch chan<- *prometheus.Desc) {
	ch <- &c.descAgents
	ch <- &c.descLeases
}

func (c *collector) Collect(ch chan<- prometheus.Metric) {
	ch <- prometheus.MustNewConstMetric(
		&c.descAgents, prometheus.GaugeValue, float64(c.agentsAlive()),
	)
	ch <- prometheus.MustNewConstMetric(
		&c.descLeases, prometheus.GaugeValue, float64(c.leasesActive()),
	)
}

// Serve starts an HTTP server on addr exposing /healthz and /metrics.
// agentsAlive and leasesActive are called on every /metrics scrape.
// The server shuts down gracefully when ctx is cancelled.
func Serve(ctx context.Context, addr string, agentsAlive, leasesActive func() int) error {
	reg := prometheus.NewRegistry()
	reg.MustRegister(RPCCounter)
	reg.MustRegister(&collector{
		agentsAlive:  agentsAlive,
		leasesActive: leasesActive,
		descAgents: *prometheus.NewDesc(
			"agentkeeper_agents_alive",
			"Number of agents currently in ALIVE or UNREACHABLE status.",
			nil, nil,
		),
		descLeases: *prometheus.NewDesc(
			"agentkeeper_leases_active",
			"Number of leases currently held.",
			nil, nil,
		),
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok\n")) //nolint:errcheck
	})
	mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))

	srv := &http.Server{Addr: addr, Handler: mux}

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutCtx) //nolint:errcheck
	}()

	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
