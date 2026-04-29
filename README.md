# AgentKeeper

Coordination infrastructure for multi-agent AI systems. A single Go binary that gives your agents a shared nervous system: register, discover each other, claim exclusive tasks, elect a leader, and enforce permissions — all over a single gRPC connection.

```
pip install agentkeeper
```

---

## Why AgentKeeper

When you run more than one AI agent, you immediately hit coordination problems that have nothing to do with the agents themselves:

- Two agents pick up the same task and both do the work
- An agent crashes mid-task and the work is silently lost
- You want multiple orchestrator instances for reliability but only one should be active
- You need to control which agents are allowed to call which tools

AgentKeeper solves these once, in a daemon, so your agents don't have to.

---

## What it does

| Subsystem | What it solves |
|---|---|
| **Agent Registry** | Agents announce themselves with a name, description, and tool list. Dead agents are detected automatically via heartbeat timeouts. Other agents and orchestrators can discover them by semantic search or tool filter. |
| **Task Queue** | Create tasks, have agents claim them exclusively, track retries and failures. Claimed tasks whose agent crashes are automatically requeued. |
| **Lease Manager** | Guarantees exactly one agent works on a resource at a time. Uses fencing tokens to protect against split-brain. Leases expire automatically if an agent crashes. |
| **Leader Election** | Run multiple orchestrator instances; only one leads. Failover is automatic and immediate when the leader dies. |
| **Entitlements** | ABAC policy engine. Controls which agents can perform which actions on which resources. DENY always wins over ALLOW. |
| **Event Bus** | Reactive pub/sub for all state changes. Subscribe to `agent.died`, `lease.expired`, `leader.changed`, and others — no polling needed. |

---

## Architecture

```
┌─────────────────────────────────────┐
│            Your application          │
│                                     │
│  Orchestrator      Agent 1  Agent 2 │
│      │               │        │     │
└──────┼───────────────┼────────┼─────┘
       │    Python SDK │        │
       └───────────────┴────────┘
                       │  gRPC :7070
       ┌───────────────▼──────────────┐
       │        AgentKeeper Daemon    │
       │                             │
       │  Registry  │  Task Queue    │
       │  Leases    │  Elections     │
       │  Entitle   │  Event Bus     │
       └─────────────────────────────┘
```

The daemon is a single Go binary with no external dependencies. The Python SDK connects over gRPC and exposes a clean Python API — no proto files, no generated stubs, no boilerplate.

---

## Quick start

**1. Get the daemon binary**

Build from source:

```bash
cd daemon
go build ./cmd/agentkeeper
```

Or download a release binary from the [releases page](https://github.com/agentkeeper/agentkeeper/releases).

**2. Install the SDK**

```bash
pip install agentkeeper
```

**3. Run**

The simplest setup uses embedded mode — the SDK starts the daemon for you:

```python
from agentkeeper import AgentKeeperClient
import json

with AgentKeeperClient.embedded() as client:

    # Agent: registers itself and loops claiming tasks
    import threading

    def worker(stop):
        with client.register("worker-1", "Does the work", "1.0.0", tools=["compute"]) as agent:
            while not stop.is_set():
                try:
                    task = client.claim_task(agent.agent_id)
                except Exception:
                    break
                result = do_work(json.loads(task.input))
                client.complete_task(task.id, agent.agent_id, json.dumps(result).encode())

    stop = threading.Event()
    t = threading.Thread(target=worker, args=(stop,), daemon=True)
    t.start()

    # Orchestrator: creates tasks and waits for results
    task = client.create_task(
        type="compute",
        input=json.dumps({"x": 42}).encode(),
        required_tools=["compute"],
    )
    result = wait_for(client, task.id)
    stop.set()
```

---

## The SDK

Full documentation is in [`sdk/python/README.md`](sdk/python/README.md). Key methods:

```python
# Connect
client = AgentKeeperClient()                     # sidecar on localhost:7070
client = AgentKeeperClient.embedded()            # start daemon in-process

# Register and heartbeat
with client.register(name, description, version, tools=[...]) as agent:
    ...  # heartbeat runs automatically

# Task queue
task = client.create_task(type, input, required_tools=[...], max_retries=2)
task = client.claim_task(agent_id)               # blocks until a task is available
client.complete_task(task_id, agent_id, output)
client.fail_task(task_id, agent_id, reason)
task = client.get_task(task_id)

# Leases (lower-level, for custom task management)
lease = client.acquire_lease(task_id, agent_id, ttl=60)
lease.renew(ttl=60)
lease.release()

# Discovery
agents = client.find(query="fetch web pages", tools=["browser"])

# Leader election
state = client.campaign(group="orchestrator:main", agent_id=agent.agent_id)

# Entitlements
client.set_policy(id, subject, action, resource, effect=PolicyEffect.ALLOW)
result = client.check_policy(subject, action, resource)

# Events
with client.watch(["agent.died", "lease.expired"], on_event):
    ...
```

---

## Dashboard

With a running daemon, open **http://localhost:9090** to see a live view of all agents, active leases, and tasks. Auto-refreshes every 5 seconds.

| Endpoint | Description |
|---|---|
| `GET /` | Live dashboard |
| `GET /healthz` | Health check (`ok` / HTTP 200) |
| `GET /metrics` | Prometheus metrics |

---

## Repository layout

```
agentkeeper/
├── proto/agentkeeper/v1/   ← single proto file; source of truth for all APIs
├── daemon/                 ← Go daemon (registry, leases, tasks, elections, entitlements)
│   ├── cmd/agentkeeper/    ← binary entrypoint
│   ├── gen/                ← generated Go stubs (committed; do not edit)
│   └── internal/           ← subsystem implementations
├── sdk/python/             ← Python SDK (published to PyPI as `agentkeeper`)
├── demo/research-pipeline/ ← working multi-agent demo
├── DESIGN.md               ← architecture decisions and proto service specs
└── SETUP.md                ← build, run, and development instructions
```

---

## Running the demo

A working multi-agent research pipeline lives in [`demo/research-pipeline/`](demo/research-pipeline/). It uses 8 agents — a search cluster, a scraping cluster, a synthesizer, and an orchestrator — to answer any research question end-to-end.

See [`demo/research-pipeline/README.md`](demo/research-pipeline/README.md) for setup and a detailed walkthrough.

---

## Building from source

See [SETUP.md](SETUP.md) for full instructions including proto regeneration, daemon flags, persistence, and metrics.

```bash
# Build daemon
cd daemon && go build ./cmd/agentkeeper

# Install Python SDK in dev mode
cd sdk/python && uv sync --group dev

# Run smoke tests
bash scripts/smoke.sh
```
