# AgentKeeper — Setup

## Prerequisites

### Go
Version 1.22 or later.  
https://go.dev/dl/

Verify: `go version`

### buf
The buf CLI drives proto linting and Go code generation.

```
# macOS / Linux
brew install bufbuild/buf/buf

# Windows (Scoop)
scoop install buf

# Or download directly from https://github.com/bufbuild/buf/releases
```

Verify: `buf --version`

### protoc-gen-go and protoc-gen-go-grpc
These are the local plugins that buf calls when generating Go stubs.

```
go install google.golang.org/protobuf/cmd/protoc-gen-go@latest
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest
```

Both binaries must be on your `PATH`. If you installed Go tools to `$GOPATH/bin`, add that to `PATH`:
```
export PATH="$PATH:$(go env GOPATH)/bin"
```

Verify: `protoc-gen-go --version` and `protoc-gen-go-grpc --version`

### uv (Python tooling)
uv manages the Python venv and all SDK dependencies. Do not use pip directly.

```
# macOS / Linux
curl -LsSf https://astral.sh/uv/install.sh | sh

# Windows (PowerShell)
powershell -ExecutionPolicy ByPass -c "irm https://astral.sh/uv/install.ps1 | iex"

# Or via pip if uv isn't available yet
pip install uv
```

Verify: `uv --version`

### make
Required to run the `Makefile` targets.

- **Linux/macOS**: already installed.
- **Windows**: available via Git Bash, WSL, or `choco install make`.

---

## First-time setup

After cloning, install the Python SDK dependencies into a local venv:

```
make install
```

This runs `uv sync --group dev` inside `sdk/python/`, creating `sdk/python/.venv` with all runtime and dev dependencies (including `grpcio-tools` for proto generation).

---

## Generating proto stubs

```
make proto
```

This runs two targets in sequence:

- **`make proto-go`** — calls `buf generate` which invokes `protoc-gen-go` and `protoc-gen-go-grpc`. Output lands in `daemon/gen/agentkeeper/v1/`.
- **`make proto-python`** — runs `grpc_tools.protoc` inside the uv venv. Output lands in `sdk/python/agentkeeper/gen/agentkeeper/v1/`. A `__init__.py` is created automatically.

To regenerate only one target: `make proto-go` or `make proto-python`.

To clean all generated files: `make clean`.

---

## Building the daemon

```
cd daemon
go mod tidy
go build ./cmd/agentkeeper
```

The binary is `daemon/agentkeeper` (or `agentkeeper.exe` on Windows).

## Running the daemon

From the `daemon/` directory:

```
./agentkeeper.exe       # Windows
./agentkeeper           # macOS / Linux
```

Or from the repo root:

```
./daemon/agentkeeper.exe
```

You should see:

```
20:11:54 server.go:54: agentkeeper listening on 0.0.0.0:7070
```

The daemon blocks until you hit `Ctrl+C`, which drains in-flight RPCs and shuts down cleanly.

### Flags

| Flag | Default | Description |
|---|---|---|
| `--addr` | `0.0.0.0:7070` | gRPC listen address |
| `--metrics-addr` | `0.0.0.0:9090` | HTTP address for `/healthz`, `/metrics`, and the dashboard |
| `--data-dir` | *(empty)* | Directory for JSON persistence. Omit for in-memory only. |

### Dashboard and metrics

With the daemon running, open **http://localhost:9090** in your browser for a live dashboard (auto-refreshes every 5 seconds).

| Endpoint | What it returns |
|---|---|
| `GET /` | Browser dashboard — agents alive, leases active |
| `GET /healthz` | `ok` with HTTP 200 — use for K8s liveness probes |
| `GET /metrics` | Prometheus text format — scrape with any Prometheus server |

To scrape metrics manually:

```
curl http://localhost:9090/metrics
```

To use with Prometheus, add a scrape job to your `prometheus.yml`:

```yaml
scrape_configs:
  - job_name: agentkeeper
    static_configs:
      - targets: ["localhost:9090"]
```

### Persistence

To keep policies and agent history across restarts, pass `--data-dir`:

```
./agentkeeper --data-dir ./data
```

Two files are written to that directory:

| File | Contents |
|---|---|
| `agents.json` | Agent cards for all alive agents |
| `policies.json` | All ABAC policies |

On restart, policies are restored as-is and agent cards come back as `DEAD` (available via `GetAgent` for audit).

## Verifying the daemon with grpcurl

Install grpcurl:

```
# Windows (Scoop)
scoop install grpcurl

# Windows (Chocolatey)
choco install grpcurl

# macOS / Linux
brew install grpcurl
```

With the daemon running in one terminal, run in another:

```
grpcurl -plaintext localhost:7070 list
```

Expected output:

```
agentkeeper.v1.ElectionService
agentkeeper.v1.EntitlementsService
agentkeeper.v1.LeaseService
agentkeeper.v1.RegistryService
```

This works because the daemon has server reflection enabled — grpcurl can introspect the API without the `.proto` file.

---

## Running the Python SDK tests

```
cd sdk/python && uv run pytest tests/
```

Or from the repo root:

```
make test
```

> No tests exist until Phase 9. The `tests/` directory is a placeholder.

---

## Adding a Python dependency

```
cd sdk/python
uv add <package>           # runtime dependency
uv add --group dev <package>  # dev-only dependency
```

---

## Proto linting

```
buf lint
```

Run from the repo root. Uses rules defined in `buf.yaml`.

## Breaking-change detection

```
buf breaking --against '.git#branch=main'
```

Compares the current proto against the `main` branch. Run this before merging any proto changes.

---

## Running the demo (research pipeline)

The `demo/research-pipeline/` directory contains a multi-agent web research pipeline built on AgentKeeper.

### Prerequisites

- A **Groq** API key (free, no credit card): https://console.groq.com
- A **Tavily** API key (free tier, 1,000 searches/month): https://app.tavily.com
- The compiled daemon binary (`daemon/agentkeeper.exe` on Windows, `daemon/agentkeeper` on Linux/macOS)

### Setup

```
cd demo/research-pipeline
cp .env.example .env
# fill in your GROQ_API_KEY, TAVILY_API_KEY, and AGENTKEEPER_BIN in .env
uv sync
```

### Run

```
uv run main.py "Compare the business models of Stripe and Adyen"
```

Replace the question with anything you like. While the pipeline is running, open **http://localhost:9090** to watch agents claim and complete tasks in real time.

### How it works

The pipeline spins up 7 worker threads and an orchestrator, all sharing one embedded AgentKeeper daemon:

1. **Orchestrator** generates 3 search queries via Groq (`llama-3.3-70b-versatile`)
2. **3 search agents** claim those tasks in parallel and call Tavily
3. **Orchestrator** collects URLs and creates scrape tasks
4. **3 scrape agents** fetch and extract text from each page in parallel
5. **Synthesizer** receives all sources and writes a cited markdown answer via Groq
