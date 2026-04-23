package observe

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const dashboardHTML = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta http-equiv="refresh" content="5">
  <title>AgentKeeper</title>
  <style>
    * { box-sizing: border-box; margin: 0; padding: 0; }
    body { font-family: system-ui, sans-serif; background: #0f1117; color: #e2e8f0; padding: 2rem; }
    h1 { font-size: 1.4rem; font-weight: 600; margin-bottom: 0.25rem; color: #fff; }
    .sub { font-size: 0.8rem; color: #64748b; margin-bottom: 2rem; }
    .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(180px, 1fr)); gap: 1rem; margin-bottom: 2rem; }
    .card { background: #1e2330; border: 1px solid #2d3548; border-radius: 10px; padding: 1.25rem 1.5rem; }
    .card .label { font-size: 0.75rem; color: #64748b; text-transform: uppercase; letter-spacing: 0.05em; margin-bottom: 0.5rem; }
    .card .value { font-size: 2.2rem; font-weight: 700; color: #38bdf8; }
    .links { display: flex; gap: 1rem; }
    .links a { font-size: 0.85rem; color: #38bdf8; text-decoration: none; background: #1e2330; border: 1px solid #2d3548; border-radius: 6px; padding: 0.4rem 0.9rem; }
    .links a:hover { background: #2d3548; }
    footer { margin-top: 2rem; font-size: 0.75rem; color: #334155; }
  </style>
</head>
<body>
  <h1>AgentKeeper</h1>
  <p class="sub">Refreshes every 5 seconds &nbsp;·&nbsp; metrics on :%s</p>
  <div class="grid">
    <div class="card"><div class="label">Agents alive</div><div class="value">%d</div></div>
    <div class="card"><div class="label">Leases active</div><div class="value">%d</div></div>
  </div>
  <div class="links">
    <a href="/metrics">Raw metrics</a>
    <a href="/healthz">Healthz</a>
  </div>
  <footer>AgentKeeper daemon</footer>
</body>
</html>`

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

// Serve starts an HTTP server on addr exposing /healthz, /metrics, and /.
// agentsAlive and leasesActive are called on every /metrics scrape and
// every dashboard render. The server shuts down gracefully when ctx is cancelled.
func Serve(ctx context.Context, addr string, agentsAlive, leasesActive func() int) error {
	reg := prometheus.NewRegistry()
	reg.MustRegister(RPCCounter)
	col := &collector{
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
	}
	reg.MustRegister(col)

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok\n")) //nolint:errcheck
	})
	mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		_, port, _ := net.SplitHostPort(addr)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, dashboardHTML, port, agentsAlive(), leasesActive())
	})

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
