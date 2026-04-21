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

```e
./damon/agentkeeper.exe
```

You should see:

```
20:11:54 server.go:54: agentkeeper listening on 0.0.0.0:7070
```

The daemon blocks until you hit `Ctrl+C`, which drains in-flight RPCs and shuts down cleanly.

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
