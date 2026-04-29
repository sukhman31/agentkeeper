package observe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// AgentRow is passed to the dashboard template for each live agent.
type AgentRow struct {
	ID     string
	Name   string
	Status string
}

// LeaseRow is passed to the dashboard template for each active lease.
type LeaseRow struct {
	TaskID    string
	AgentID   string
	ExpiresIn string
}

// TaskRow is passed to the dashboard template for each task.
type TaskRow struct {
	ID     string
	Type   string
	Status string
	Agent  string
}

var dashboardTmpl = template.Must(template.New("dashboard").Funcs(template.FuncMap{
	"taskBadge": func(status string) string {
		switch status {
		case "PENDING":
			return "pending"
		case "CLAIMED":
			return "claimed"
		case "COMPLETED":
			return "completed"
		case "FAILED":
			return "failed"
		case "DEAD":
			return "dead"
		default:
			return ""
		}
	},
}).Parse(`<!DOCTYPE html>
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
    h2 { font-size: 0.9rem; font-weight: 600; color: #94a3b8; text-transform: uppercase; letter-spacing: 0.06em; margin-bottom: 0.75rem; margin-top: 2rem; }
    table { width: 100%; border-collapse: collapse; font-size: 0.85rem; margin-bottom: 1rem; }
    th { text-align: left; padding: 0.5rem 0.75rem; color: #64748b; font-weight: 500; border-bottom: 1px solid #2d3548; }
    td { padding: 0.55rem 0.75rem; border-bottom: 1px solid #1e2330; color: #cbd5e1; }
    tr:last-child td { border-bottom: none; }
    .id { font-family: monospace; font-size: 0.78rem; color: #64748b; }
    .badge { display: inline-block; padding: 0.15rem 0.5rem; border-radius: 999px; font-size: 0.7rem; font-weight: 600; }
    .alive { background: #14432a; color: #4ade80; }
    .unreachable { background: #3b2000; color: #fb923c; }
    .pending { background: #1e2d4a; color: #60a5fa; }
    .claimed { background: #2d1e4a; color: #c084fc; }
    .completed { background: #14432a; color: #4ade80; }
    .failed { background: #3b2000; color: #fb923c; }
    .dead { background: #2a1a1a; color: #f87171; }
    .empty { color: #334155; font-style: italic; padding: 0.75rem; }
    .links { display: flex; gap: 1rem; margin-top: 2rem; }
    .links a { font-size: 0.85rem; color: #38bdf8; text-decoration: none; background: #1e2330; border: 1px solid #2d3548; border-radius: 6px; padding: 0.4rem 0.9rem; }
    .links a:hover { background: #2d3548; }
    footer { margin-top: 2rem; font-size: 0.75rem; color: #334155; }
  </style>
</head>
<body>
  <h1>AgentKeeper</h1>
  <p class="sub">Refreshes every 5 seconds &nbsp;·&nbsp; metrics on :{{.Port}}</p>

  <div class="grid">
    <div class="card"><div class="label">Agents alive</div><div class="value">{{len .Agents}}</div></div>
    <div class="card"><div class="label">Leases active</div><div class="value">{{len .Leases}}</div></div>
  </div>

  <h2>Agents</h2>
  <table>
    <thead><tr><th>Name</th><th>ID</th><th>Status</th></tr></thead>
    <tbody>
    {{- if .Agents}}
      {{- range .Agents}}
      <tr>
        <td>{{.Name}}</td>
        <td class="id">{{.ID}}</td>
        <td><span class="badge {{if eq .Status "ALIVE"}}alive{{else}}unreachable{{end}}">{{.Status}}</span></td>
      </tr>
      {{- end}}
    {{- else}}
      <tr><td colspan="3" class="empty">No agents registered</td></tr>
    {{- end}}
    </tbody>
  </table>

  <h2>Leases</h2>
  <table>
    <thead><tr><th>Task ID</th><th>Held by</th><th>Expires in</th></tr></thead>
    <tbody>
    {{- if .Leases}}
      {{- range .Leases}}
      <tr>
        <td>{{.TaskID}}</td>
        <td class="id">{{.AgentID}}</td>
        <td>{{.ExpiresIn}}</td>
      </tr>
      {{- end}}
    {{- else}}
      <tr><td colspan="3" class="empty">No active leases</td></tr>
    {{- end}}
    </tbody>
  </table>

  <h2>Tasks</h2>
  <table>
    <thead><tr><th>Type</th><th>ID</th><th>Status</th><th>Agent</th></tr></thead>
    <tbody>
    {{- if .Tasks}}
      {{- range .Tasks}}
      <tr>
        <td>{{.Type}}</td>
        <td class="id">{{.ID}}</td>
        <td><span class="badge {{taskBadge .Status}}">{{.Status}}</span></td>
        <td class="id">{{if .Agent}}{{.Agent}}{{else}}—{{end}}</td>
      </tr>
      {{- end}}
    {{- else}}
      <tr><td colspan="4" class="empty">No tasks</td></tr>
    {{- end}}
    </tbody>
  </table>

  <div class="links">
    <a href="/metrics">Raw metrics</a>
    <a href="/healthz">Healthz</a>
  </div>
  <footer>AgentKeeper daemon</footer>
</body>
</html>`))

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
// All provider funcs are called on every dashboard render or metrics scrape.
// The server shuts down gracefully when ctx is cancelled.
func Serve(
	ctx context.Context,
	addr string,
	agentsAlive func() int,
	leasesActive func() int,
	listAgents func() []AgentRow,
	listLeases func() []LeaseRow,
	listTasks func() []TaskRow,
) error {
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

	_, port, _ := net.SplitHostPort(addr)

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok\n")) //nolint:errcheck
	})
	mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		data := struct {
			Port   string
			Agents []AgentRow
			Leases []LeaseRow
			Tasks  []TaskRow
		}{
			Port:   port,
			Agents: listAgents(),
			Leases: listLeases(),
			Tasks:  listTasks(),
		}
		var buf bytes.Buffer
		if err := dashboardTmpl.Execute(&buf, data); err != nil {
			http.Error(w, "template error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(buf.Bytes()) //nolint:errcheck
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

func FmtDuration(d time.Duration) string {
	if d <= 0 {
		return "expired"
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm%ds", int(d.Minutes()), int(d.Seconds())%60)
}
