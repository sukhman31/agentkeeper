# AgentKeeper — Design Specification

## Philosophy

A single Go binary with no mandatory external dependencies. Agents register, heartbeat, acquire leases, and elect leaders via gRPC. The Python SDK is the primary interface — framework-agnostic and designed so that adding it to an existing LangGraph or CrewAI setup is a 10-line change.

---

## Repository Layout

```
agentkeeper/
├── proto/agentkeeper/v1/agentkeeper.proto   ← single source of truth for all APIs
├── daemon/
│   ├── cmd/agentkeeper/main.go              ← binary entrypoint
│   ├── gen/                                 ← generated Go stubs (never edit)
│   └── internal/
│       ├── store/      ← storage interface + MemStore + RaftStore
│       ├── eventbus/   ← in-process pub/sub + gRPC streaming bridge
│       ├── registry/   ← Agent Registry implementation
│       ├── lease/      ← Lease Manager implementation
│       ├── election/   ← Leader Election implementation
│       ├── capability/ ← Capability Index (embeddings + ANN search)
│       └── entitle/    ← Entitlements (ABAC policy engine)
├── sdk/python/
│   ├── agentkeeper/    ← public Python package
│   └── gen/            ← generated Python stubs (never edit)
├── buf.yaml            ← buf lint + breaking-change config
├── buf.gen.yaml        ← Go codegen config
└── Makefile            ← `make proto` regenerates all stubs
```

---

## MVP Design Decisions

These were locked before Phase 1 implementation began.

| Decision | Choice | Rationale |
|---|---|---|
| Embedding location | Bundle `all-MiniLM-L6-v2` via ONNX Runtime in the daemon binary | Self-contained; no network dependency at startup. External adapter interface (OpenAI, Cohere, Ollama) available as opt-in. |
| Policy language | Declarative JSON ABAC with glob wildcard matching for MVP | Microsecond in-process evaluation. `PolicyEngine` interface defined so OPA can be swapped in as an optional backend later. |
| Audit log | Separate key prefix (`audit/...`) in the same storage backend | Immutable append-only writes, no TTL. Keeps audit separate from operational state without a new system dependency. |

---

## Proto Services

All four services are defined in `proto/agentkeeper/v1/agentkeeper.proto`.  
Go module path: `github.com/agentkeeper/daemon`.  
Generated Go package: `github.com/agentkeeper/daemon/gen/agentkeeper/v1`.

### RegistryService

The foundation subsystem. Implements the ZooKeeper ephemeral node pattern with a richer data model.

**Lifecycle:**
1. Agent calls `Register` with an `AgentCard` → receives an ephemeral `agent_id`.
2. Agent calls `Heartbeat` every `ttl_seconds/2` to keep the record alive. The SDK background task does this automatically.
3. If heartbeats stop: `ALIVE → UNREACHABLE` (after 1 missed TTL), then `UNREACHABLE → DEAD` (after 3× TTL grace period).
4. On `DEAD`: daemon fires `agent.died` on the Event Bus. Lease Manager and Election subsystems react via internal subscriptions.
5. Agent calls `Deregister` for clean shutdown — immediately transitions to `DEAD` without waiting for the grace period.

**RPCs:**

| RPC | Request | Response | Notes |
|---|---|---|---|
| `Register` | `AgentCard` + `ttl_seconds` | `agent_id` | Starts heartbeat timer |
| `Heartbeat` | `agent_id` | empty | Resets TTL timer |
| `Deregister` | `agent_id` | empty | Immediate DEAD transition |
| `GetAgent` | `agent_id` | `AgentInfo` | Works for any status; used for audit |
| `Find` | `query` + `tools` filter + `limit` | `[]AgentInfo` | Semantic search over ALIVE agents only |
| `Watch` | topic prefix list | `stream Event` | Server-streaming; empty list = all topics |

### LeaseService

Solves the double-execution problem in distributed task assignment.

**Fencing token mechanism:** A globally monotonic `uint64` stored via Compare-And-Swap. Every `AcquireLease` call increments the counter atomically. When two agents race for `task_id`, only one wins the CAS — the other gets `acquired=false`. The winner's token must accompany every subsequent write to the storage layer; stale writers with lower tokens are rejected even if they come back after a crash.

**Task ownership:** The Lease Manager is a mutex-by-string-key primitive. It has no knowledge of whether a `task_id` refers to a real task — that is intentional. The orchestrator is responsible for creating tasks (writing them to its own storage or to AgentKeeper's store) and obtaining a `task_id`. It then calls `AcquireLease(task_id)` to claim that task for a specific agent. Other agents that want the same task race via `AcquireLease`; only the one that wins `acquired=true` proceeds. The semantic meaning of `task_id` is entirely up to the caller.

**Crash recovery:** If an agent crashes mid-task, its lease TTL expires, `lease.expired` is fired, and another agent can acquire it. The daemon also releases all leases belonging to a `DEAD` agent immediately via its internal subscription to `agent.died`.

**RPCs:**

| RPC | Request | Response | Notes |
|---|---|---|---|
| `AcquireLease` | `task_id` + `agent_id` + `ttl_seconds` | `Lease` + `acquired` bool | No error if already held — caller decides |
| `RenewLease` | `task_id` + `agent_id` + `FencingToken` + optional new TTL | updated `Lease` | Token mismatch → PERMISSION_DENIED |
| `ReleaseLease` | `task_id` + `agent_id` + `FencingToken` | empty | Token mismatch → PERMISSION_DENIED |

### ElectionService

Prevents multiple orchestrators from simultaneously driving the same workflow.

**Group:** Any string key, scoped to a workflow or role (e.g. `orchestrator:pipeline-A`). Multiple independent elections can run concurrently with different group names.

**Internals:** Candidates are stored as a sorted set; the daemon's embedded Raft consensus elects deterministically among them. When the leader's heartbeat stops and the agent goes `DEAD`, re-election fires immediately among the remaining candidates. The `term` counter increments on every election event so watchers can detect a change even if the same agent wins twice (e.g. after a network partition).

**RPCs:**

| RPC | Request | Response | Notes |
|---|---|---|---|
| `Campaign` | `group` + `agent_id` | current `ElectionState` | Idempotent; already a candidate is a no-op |
| `Resign` | `group` + `agent_id` | empty | Triggers immediate re-election |
| `WatchElection` | `group` | `stream Event` | Streams `leader.changed` events for this group |

### EntitlementsService

ABAC policy engine. Controls which agents can call which tools or interact with which other agents.

**Subject identity:** Derived from `AgentCard.name` (e.g. `agent:scraper-7`).

**Evaluation order:**
1. Collect all policies whose `subject`, `action`, and `resource` match the request (glob wildcards supported).
2. If any `DENY` matches → reject.
3. If at least one `ALLOW` matches and no `DENY` → permit.
4. Otherwise → deny by default.

**Enforcement:** A gRPC unary interceptor in the daemon evaluates policies on every RPC that involves one agent acting on another. `CheckPolicy` exposes the same evaluation to application code.

**Hot-reload:** The daemon's storage `Watch` listener picks up policy writes and refreshes the in-memory policy set without restart.

**RPCs:**

| RPC | Request | Response | Notes |
|---|---|---|---|
| `SetPolicy` | `Policy` | `Policy` | Create or replace by `id` |
| `DeletePolicy` | `id` | empty | |
| `ListPolicies` | optional `subject_prefix` | `[]Policy` | |
| `CheckPolicy` | subject + action + resource | `allowed` bool + `reason` | Explicit check for orchestrator code |

---

## Message Types

### AgentCard
Self-description submitted at registration. A2A-compatible fields.

| Field | Type | Purpose |
|---|---|---|
| `name` | string | Human-readable, unique within a deployment. Becomes the entitlement subject identity. |
| `description` | string | Primary text for semantic embedding. Write full sentences, not labels. |
| `version` | string | Semver. Used for audit; no routing logic depends on it in MVP. |
| `capabilities` | `[]Capability` | Each capability has `name` + `description`. Descriptions are concatenated and embedded for vector search. |
| `tools` | `[]string` | Tool identifiers used as hard filter in `Find`. E.g. `"browser"`, `"pdf_reader"`. |
| `metadata` | `map<string,string>` | Framework-specific key-value pairs. Not indexed. |

### AgentInfo
Runtime record for a registered agent. Static card + ephemeral state.

| Field | Purpose |
|---|---|
| `agent_id` | Ephemeral UUID assigned by daemon. Not stable across restarts. |
| `card` | The original `AgentCard` as submitted. |
| `status` | `ALIVE`, `UNREACHABLE`, or `DEAD`. |
| `registered_at` | Wall clock at registration. |
| `last_heartbeat_at` | Updated on every successful `Heartbeat` call. |

### FencingToken
A `uint64` that is globally monotonically increasing. Stored via Compare-And-Swap. Any write using a token older than the current value for that key is rejected by the storage layer. This is the mechanism that makes `ReleaseLease` safe: a crashed-and-restarted agent that tries to release a lease it no longer owns will be rejected even if it comes back before the TTL expires.

### Lease
The credential returned by `AcquireLease`. Contains the `FencingToken` the holder must present on all subsequent `RenewLease` and `ReleaseLease` calls. `expires_at` is informational; the daemon enforces expiry independently.

### ElectionState
Snapshot of one named election group. `term` is the logical clock — it increments on every election event regardless of whether the same agent wins.

### Event
The envelope type for all Event Bus messages. `topic` is the routing key (e.g. `agent.registered`, `lease.expired`). `payload` is a `google.protobuf.Any` carrying the concrete message for that topic. `sequence_number` is globally monotonic across all topics on one daemon node — useful for consumers that need to detect gaps or replay.

**Built-in topics:**

| Topic | Payload type | Published by |
|---|---|---|
| `agent.registered` | `AgentInfo` | Registry |
| `agent.unreachable` | `AgentInfo` | Registry |
| `agent.died` | `AgentInfo` | Registry |
| `lease.acquired` | `Lease` | Lease Manager |
| `lease.renewed` | `Lease` | Lease Manager |
| `lease.expired` | `Lease` | Lease Manager |
| `lease.released` | `Lease` | Lease Manager |
| `leader.changed` | `ElectionState` | Election |

### Policy
One ABAC rule. `subject`, `action`, and `resource` all support glob wildcards (`*`). Evaluation is described in the EntitlementsService section above.

---

## Deployment Modes

| Mode | How | Use case |
|---|---|---|
| Embedded | `AgentKeeper(mode="embedded")` in Python — SDK spawns daemon subprocess on ephemeral port | Local dev, tests; zero operational overhead |
| Sidecar | One daemon process per host, agents connect to `localhost:7070` | Single-server production |
| Cluster | 3 or 5 daemon nodes with Raft consensus; agents connect to any node | HA production, Kubernetes StatefulSet |

Cluster mode is a future phase. Embedded and sidecar are Phase 10. Phases 2–10 target a single-node daemon.

---

### TaskService (Phase 12)

A first-class task queue built on top of the existing primitives. Removes the need for implementers to manage their own task storage, queueing, and requeue logic.

**Task state machine:** `PENDING → CLAIMED → COMPLETED` or `CLAIMED → FAILED → PENDING` (up to `max_retries`). Claimed tasks whose lease expires or whose agent dies are automatically requeued to `PENDING` via internal event bus subscriptions.

**RPCs:**

| RPC | Request | Response | Notes |
|---|---|---|---|
| `CreateTask` | `input` (bytes) + `type` + optional `required_tools` + `max_retries` | `Task` | Orchestrator calls this on incoming requests |
| `ClaimTask` | `agent_id` + optional `required_tools` filter | `Task` | Agent claims next PENDING task matching its tools; blocks until one is available |
| `CompleteTask` | `task_id` + `agent_id` + `output` (bytes) | empty | Marks COMPLETED, stores output |
| `FailTask` | `task_id` + `agent_id` + `reason` | empty | Increments retry count; requeues to PENDING or marks DEAD if retries exhausted |
| `GetTask` | `task_id` | `Task` | Inspect any task by ID |
| `ListTasks` | optional `status` filter | `[]Task` | Monitoring and admin |

**Task routing:** `ClaimTask` uses the capability index to match tasks' `required_tools` against the claiming agent's registered tools. An agent with `tools=["browser"]` will only be given tasks that require `browser`.

**Auto-requeue triggers:** The daemon subscribes internally to `lease.expired` and `agent.died`. Both transitions immediately requeue any CLAIMED tasks owned by the affected lease/agent without waiting for the next `ClaimTask` call.

---

## Phase Status

| Phase | Description | Status |
|---|---|---|
| 0 | MVP decisions | Complete |
| 1 | Proto definitions + repo skeleton | Complete |
| 2 | Daemon scaffold + storage interface | Complete |
| 3 | Event Bus | Complete |
| 4 | Agent Registry | Complete |
| 5 | Lease Manager | Complete |
| 6 | Leader Election | Complete |
| 7 | Capability Index | Complete |
| 8 | Entitlements | Complete |
| 9 | Python SDK | Complete |
| 10 | Deployment modes | Complete |
| 11 | Observability: /healthz + /metrics (Prometheus) | Complete |
| 12 | Task Service | Complete |
