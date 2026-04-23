# AgentKeeper Python SDK

Coordination infrastructure for AI agent systems. AgentKeeper gives your agents a shared nervous system: they can register themselves, discover each other, claim exclusive tasks, elect a leader, and enforce who is allowed to do what — all over a single gRPC connection.

## What it does

| Feature | What it solves |
|---|---|
| **Agent Registry** | Agents announce themselves with a description and tool list. Dead agents are detected automatically via heartbeat timeouts. |
| **Semantic Search** | Find the right agent for a task using a natural language query. |
| **Lease Manager** | Guarantees exactly one agent works on a given task at a time. Leases expire automatically if an agent crashes. |
| **Leader Election** | Multiple orchestrator instances stand by; only one leads. Failover is automatic when the leader dies. |
| **Entitlements** | ABAC policy engine. Controls which agents can call which tools. DENY rules always override ALLOW. |

## Installation

```bash
pip install agentkeeper
```

The SDK connects to a running AgentKeeper daemon. Download the binary for your platform from the [releases page](https://github.com/agentkeeper/agentkeeper/releases) and run it:

```bash
./agentkeeper   # listens on :7070 by default
```

## Quick start

```python
from agentkeeper import AgentKeeperClient, PolicyEffect

client = AgentKeeperClient(host="localhost", port=7070)

# Register an agent — heartbeat runs automatically in the background
with client.register(
    name="scraper-1",
    description="Fetches and parses web pages",
    version="1.0.0",
    tools=["browser", "http_client"],
) as agent:
    print(agent.agent_id)  # e.g. "a3f9..."

    # Acquire an exclusive lease for a task
    lease = client.acquire_lease("task:scrape-homepage", agent.agent_id, ttl=60)
    if lease:
        with lease:
            print("I own this task, doing work...")
            # lease is released automatically on exit

# Agent is deregistered automatically when the `with` block exits
```

## Connecting

```python
# Default: localhost:7070
client = AgentKeeperClient()

# Custom host/port
client = AgentKeeperClient(host="agentkeeper.internal", port=7070)

# Use as a context manager to close the channel on exit
with AgentKeeperClient() as client:
    ...
```

## Agent Registry

### Register an agent

```python
with client.register(
    name="analyst-1",          # unique name within your deployment
    description="Reads data and produces summaries using GPT-4",
    version="2.1.0",
    tools=["sql_runner", "pdf_reader"],
    metadata={"team": "data", "region": "us-east"},
    ttl=30,                    # seconds before heartbeat is required
) as agent:
    print(agent.agent_id)
    # background thread sends Heartbeat every ttl/2 seconds automatically
```

The `ttl` controls how quickly a crashed agent is detected. An agent that stops heartbeating transitions `ALIVE → UNREACHABLE → DEAD`. Once `DEAD`, all its leases are released and it is removed from elections.

### Find agents

```python
# Semantic search — returns agents ranked by relevance to the query
agents = client.find(query="fetch and parse web pages", limit=5)

# Hard filter by tools — only returns agents that have ALL listed tools
agents = client.find(tools=["browser", "http_client"])

# Combine: semantic ranking within the tool-filtered set
agents = client.find(
    query="scrape structured data from HTML",
    tools=["browser"],
    limit=3,
)

for agent in agents:
    print(agent.agent_id, agent.card.name, agent.status)
```

### Inspect an agent

```python
from agentkeeper import AgentStatus

info = client.get_agent(agent_id)
print(info.card.name)          # "scraper-1"
print(info.status)             # AgentStatus.ALIVE
print(info.registered_at)      # datetime
print(info.last_heartbeat_at)  # datetime
```

## Lease Manager

Leases solve the double-execution problem: when two agents race to pick up the same task, only one wins. The winning agent holds an exclusive lock until the work is done, the TTL expires, or the agent dies.

### Acquire a lease

```python
lease = client.acquire_lease(
    task_id="task:process-invoice-42",  # any string key
    agent_id=agent.agent_id,
    ttl=120,                            # seconds
)

if lease is None:
    print("Another agent already owns this task")
else:
    print(f"I own it. Token: {lease.lease.token}")
    lease.release()
```

### Use as a context manager (recommended)

```python
lease = client.acquire_lease("task:process-invoice-42", agent.agent_id)
if lease:
    with lease:
        do_work()
    # lease.release() called automatically on exit, even on exception
```

### Renew a lease for long-running tasks

```python
with client.acquire_lease("task:long-job", agent.agent_id, ttl=60) as lease:
    for chunk in process_large_file():
        lease.renew(ttl=60)  # reset the TTL after each chunk
        process(chunk)
```

### Typical orchestrator pattern

```python
agents = client.find(query="process invoices", tools=["pdf_reader"])

for agent in agents:
    lease = client.acquire_lease("task:invoice-42", agent.agent_id)
    if lease:
        # This agent won the race — assign the work
        assign_task(agent.agent_id, "task:invoice-42")
        break
```

## Leader Election

Use leader election when you run multiple orchestrator instances for high availability. Only one is active at a time; the others are hot standbys.

```python
with client.register("orchestrator", "Pipeline orchestrator", "1.0.0") as orch:

    state = client.campaign(group="orchestrator:pipeline-A", agent_id=orch.agent_id)

    if state.leader_agent_id == orch.agent_id:
        print("I am the leader — running the pipeline")
        run_pipeline()
    else:
        print(f"Standby — leader is {state.leader_agent_id}")
        wait_for_leadership_change()
```

When the leader's agent dies (crash, `deregister()`, or heartbeat timeout), the daemon immediately re-elects from the remaining candidates and increments `term`. A new candidate joining never displaces the current leader — only death or `resign()` does.

```python
# Graceful handoff: resign so a standby takes over immediately
client.resign(group="orchestrator:pipeline-A", agent_id=orch.agent_id)
```

```python
# Check the current leader without campaigning
state = client.campaign("orchestrator:pipeline-A", orch.agent_id)
print(state.leader_agent_id)
print(state.term)        # logical clock — increments on every election event
print(state.elected_at)  # datetime
```

## Entitlements

The entitlements engine controls which agents can perform which actions on which resources. All three fields (`subject`, `action`, `resource`) support `*` as a wildcard.

### Set policies

```python
from agentkeeper import PolicyEffect

# Allow the orchestrator to call any tool
client.set_policy(
    id="allow-orch-all",
    subject="agent:orchestrator",
    action="call",
    resource="tool:*",
    effect=PolicyEffect.ALLOW,
)

# Deny the scraper from writing files (even if a broader allow exists)
client.set_policy(
    id="deny-scraper-write",
    subject="agent:scraper",
    action="call",
    resource="tool:write_file",
    effect=PolicyEffect.DENY,
)
```

DENY always wins. If both an ALLOW and a DENY match the same request, the request is rejected.

### Check a policy

```python
result = client.check_policy(
    subject="agent:scraper",
    action="call",
    resource="tool:write_file",
)
print(result.allowed)  # False
print(result.reason)   # 'denied by policy "deny-scraper-write"'
```

Use `check_policy` in your tool handlers before executing any action:

```python
def call_tool(agent_name: str, tool: str):
    result = client.check_policy(
        subject=f"agent:{agent_name}",
        action="call",
        resource=f"tool:{tool}",
    )
    if not result.allowed:
        raise PermissionError(result.reason)
    run_tool(tool)
```

### List and delete policies

```python
# All policies
policies = client.list_policies()

# Filtered by subject prefix
scraper_policies = client.list_policies(subject_prefix="agent:scraper")

# Delete by id
client.delete_policy("deny-scraper-write")
```

## Data types

All methods return plain Python dataclasses, not proto objects.

```python
from agentkeeper import (
    AgentCard,      # name, description, version, tools, metadata
    AgentInfo,      # agent_id, card, status, registered_at, last_heartbeat_at
    AgentStatus,    # ALIVE | UNREACHABLE | DEAD
    Lease,          # task_id, holder_agent_id, token, acquired_at, expires_at
    ElectionState,  # group, leader_agent_id, term, elected_at
    Policy,         # id, subject, action, resource, effect
    PolicyEffect,   # ALLOW | DENY
    CheckResult,    # allowed, reason
)
```

## Error handling

The SDK surfaces gRPC errors as `grpc.RpcError`. The most common cases:

```python
import grpc

try:
    lease.renew()
except grpc.RpcError as e:
    if e.code() == grpc.StatusCode.PERMISSION_DENIED:
        print("Token mismatch — lease was taken by another agent")
    elif e.code() == grpc.StatusCode.NOT_FOUND:
        print("Agent or lease no longer exists")
    else:
        raise
```

## Running the tests

The test suite requires a running daemon:

```bash
# Terminal 1
./agentkeeper

# Terminal 2
cd sdk/python
uv run pytest tests/ -v
```
