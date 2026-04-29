#!/usr/bin/env bash
# Smoke tests for the AgentKeeper daemon.
# Requires: grpcurl on PATH, daemon binary built at daemon/agentkeeper.exe (or daemon/agentkeeper).
# Usage:     bash scripts/smoke.sh
#            make smoke   (builds daemon first)

# Ensure Scoop shims are on PATH (make inherits a stripped PATH from PowerShell).
export PATH="$HOME/scoop/shims:$PATH"

DAEMON="./daemon/agentkeeper.exe"
if [[ ! -f "$DAEMON" ]]; then
  DAEMON="./daemon/agentkeeper"
fi
ADDR="localhost:7070"
PASS=0
FAIL=0

# ── Helpers ───────────────────────────────────────────────────────────────────

grpc() {
  # grpcurl expects: grpcurl [flags] host:port method
  # We receive:      grpc [flags] method
  # So we split off the last arg (method) and insert $ADDR before it.
  local args=("$@")
  local method="${args[-1]}"
  local flags=("${args[@]:0:${#args[@]}-1}")
  grpcurl -plaintext "${flags[@]}" "$ADDR" "$method" 2>&1 || true
}

print_response() {
  local label="$1" body="$2"
  echo "  ┌─ $label"
  echo "$body" | sed 's/^/  │ /'
  echo "  └─"
}

ok() {
  echo "  PASS  $1"
  PASS=$((PASS + 1))
}

fail() {
  local label="$1" reason="$2"
  echo "  FAIL  $label"
  echo "        $reason"
  FAIL=$((FAIL + 1))
}

assert_contains() {
  local label="$1" needle="$2" haystack="$3"
  if echo "$haystack" | grep -q "$needle"; then
    ok "$label"
  else
    fail "$label" "expected '$needle' — got: $(echo "$haystack" | head -3)"
  fi
}

assert_not_contains() {
  local label="$1" needle="$2" haystack="$3"
  if ! echo "$haystack" | grep -q "$needle"; then
    ok "$label"
  else
    fail "$label" "did not expect '$needle' in output"
  fi
}

cleanup() {
  kill "$DAEMON_PID" 2>/dev/null || true
  wait "$DAEMON_PID" 2>/dev/null || true
}

# ── Kill any existing daemon on :7070 ────────────────────────────────────────

existing=$(netstat -ano 2>/dev/null | grep ":7070 " | grep LISTENING | awk '{print $5}' | head -1 || true)
if [[ -n "$existing" ]]; then
  echo "Killing existing process on :7070 (PID $existing)"
  cmd.exe /c "taskkill /PID $existing /F" > /dev/null 2>&1 || true
  sleep 1
fi

# ── Start daemon ──────────────────────────────────────────────────────────────

echo "Starting daemon..."
"$DAEMON" &
DAEMON_PID=$!
trap cleanup EXIT
sleep 1

if ! kill -0 "$DAEMON_PID" 2>/dev/null; then
  echo "ERROR: daemon failed to start"
  exit 1
fi
echo "Daemon running (PID $DAEMON_PID)"
echo ""

# ── Phase 2: server scaffold ──────────────────────────────────────────────────

echo "Phase 2 — gRPC server"

out=$(grpc list)
print_response "list" "$out"
assert_contains "reflection: RegistryService listed"     "RegistryService"     "$out"
assert_contains "reflection: LeaseService listed"        "LeaseService"        "$out"
assert_contains "reflection: ElectionService listed"     "ElectionService"     "$out"
assert_contains "reflection: EntitlementsService listed" "EntitlementsService" "$out"
echo ""

# ── Phase 4: agent registry ───────────────────────────────────────────────────

echo "Phase 4 — Agent Registry"

out=$(grpc -d '{
  "card": {
    "name": "smoke-agent-1",
    "description": "Smoke test agent",
    "version": "1.0.0",
    "tools": ["browser", "pdf_reader"]
  },
  "ttl_seconds": 30
}' agentkeeper.v1.RegistryService/Register)
print_response "Register" "$out"
assert_contains "Register: returns agentId" "agentId" "$out"
AGENT_ID=$(echo "$out" | grep -o '"agentId": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')

out=$(grpc -d "{\"agent_id\": \"$AGENT_ID\"}" agentkeeper.v1.RegistryService/GetAgent)
print_response "GetAgent" "$out"
assert_contains "GetAgent: status is ALIVE" "AGENT_STATUS_ALIVE" "$out"
assert_contains "GetAgent: correct name"    "smoke-agent-1"      "$out"

out=$(grpc -d "{\"agent_id\": \"$AGENT_ID\"}" agentkeeper.v1.RegistryService/Heartbeat)
print_response "Heartbeat" "$out"
assert_not_contains "Heartbeat: no error" "Code:" "$out"

out=$(grpc -d '{"tools": ["browser"]}' agentkeeper.v1.RegistryService/Find)
print_response "Find (tools=[browser])" "$out"
assert_contains "Find: returns agent matching tool filter" "smoke-agent-1" "$out"

out=$(grpc -d '{"tools": ["sql_runner"]}' agentkeeper.v1.RegistryService/Find)
print_response "Find (tools=[sql_runner])" "$out"
assert_not_contains "Find: excludes agent missing tool" "smoke-agent-1" "$out"

out=$(grpc -d "{\"agent_id\": \"$AGENT_ID\"}" agentkeeper.v1.RegistryService/Deregister)
print_response "Deregister" "$out"
assert_not_contains "Deregister: no error" "Code:" "$out"

out=$(grpc -d "{\"agent_id\": \"$AGENT_ID\"}" agentkeeper.v1.RegistryService/GetAgent)
print_response "GetAgent (after Deregister)" "$out"
assert_contains "GetAgent: status is DEAD after Deregister" "AGENT_STATUS_DEAD" "$out"

out=$(grpc -d '{}' agentkeeper.v1.RegistryService/Find)
print_response "Find (after Deregister)" "$out"
assert_not_contains "Find: dead agent not returned" "smoke-agent-1" "$out"

echo ""

# ── Phase 5: lease manager ────────────────────────────────────────────────────

echo "Phase 5 — Lease Manager"

# Register a fresh agent to use as lease holder
out=$(grpc -d '{
  "card": {"name": "lease-agent-1", "description": "Lease test agent", "version": "1.0.0", "tools": []},
  "ttl_seconds": 30
}' agentkeeper.v1.RegistryService/Register)
LEASE_AGENT=$(echo "$out" | grep -o '"agentId": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')

# Acquire a lease
out=$(grpc -d "{\"task_id\": \"task:smoke-1\", \"agent_id\": \"$LEASE_AGENT\", \"ttl_seconds\": 30}" \
  agentkeeper.v1.LeaseService/AcquireLease)
print_response "AcquireLease" "$out"
assert_contains "AcquireLease: acquired=true"     '"acquired": true' "$out"
assert_contains "AcquireLease: has fencing token" "token"            "$out"
FENCING_TOKEN=$(echo "$out" | grep -o '"value": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')

# Second agent tries to acquire the same task — should fail
out=$(grpc -d '{"task_id": "task:smoke-1", "agent_id": "other-agent", "ttl_seconds": 30}' \
  agentkeeper.v1.LeaseService/AcquireLease)
print_response "AcquireLease (already held)" "$out"
assert_not_contains "AcquireLease: acquired=false when held" '"acquired": true' "$out"
assert_contains     "AcquireLease: returns current holder"   "$LEASE_AGENT"     "$out"

# Renew with correct token
out=$(grpc -d "{\"task_id\": \"task:smoke-1\", \"agent_id\": \"$LEASE_AGENT\", \"token\": {\"value\": \"$FENCING_TOKEN\"}, \"ttl_seconds\": 30}" \
  agentkeeper.v1.LeaseService/RenewLease)
print_response "RenewLease" "$out"
assert_contains     "RenewLease: success"      "expiresAt"  "$out"
assert_not_contains "RenewLease: no error"     "Code:"      "$out"

# Renew with wrong token — should be rejected
out=$(grpc -d "{\"task_id\": \"task:smoke-1\", \"agent_id\": \"$LEASE_AGENT\", \"token\": {\"value\": \"9999\"}, \"ttl_seconds\": 30}" \
  agentkeeper.v1.LeaseService/RenewLease)
print_response "RenewLease (wrong token)" "$out"
assert_contains "RenewLease: rejected on token mismatch" "PermissionDenied" "$out"

# Release with correct token
out=$(grpc -d "{\"task_id\": \"task:smoke-1\", \"agent_id\": \"$LEASE_AGENT\", \"token\": {\"value\": \"$FENCING_TOKEN\"}}" \
  agentkeeper.v1.LeaseService/ReleaseLease)
print_response "ReleaseLease" "$out"
assert_not_contains "ReleaseLease: no error" "Code:" "$out"

# After release the task is free — a new agent can acquire it
out=$(grpc -d '{"task_id": "task:smoke-1", "agent_id": "new-agent", "ttl_seconds": 30}' \
  agentkeeper.v1.LeaseService/AcquireLease)
print_response "AcquireLease (after Release)" "$out"
assert_contains "AcquireLease: acquired after release" '"acquired": true' "$out"

echo ""

# ── Phase 6: leader election ──────────────────────────────────────────────────

echo "Phase 6 — Leader Election"

# Register two orchestrator agents
out=$(grpc -d '{"card": {"name": "orch-1", "description": "Orchestrator 1", "version": "1.0.0", "tools": []}, "ttl_seconds": 30}' \
  agentkeeper.v1.RegistryService/Register)
ORCH_1=$(echo "$out" | grep -o '"agentId": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')

out=$(grpc -d '{"card": {"name": "orch-2", "description": "Orchestrator 2", "version": "1.0.0", "tools": []}, "ttl_seconds": 30}' \
  agentkeeper.v1.RegistryService/Register)
ORCH_2=$(echo "$out" | grep -o '"agentId": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')

# Both campaign for the same group
out=$(grpc -d "{\"group\": \"orchestrator:pipeline-A\", \"agent_id\": \"$ORCH_1\"}" \
  agentkeeper.v1.ElectionService/Campaign)
print_response "Campaign (orch-1)" "$out"
assert_contains "Campaign: returns state" "leaderAgentId" "$out"

out=$(grpc -d "{\"group\": \"orchestrator:pipeline-A\", \"agent_id\": \"$ORCH_2\"}" \
  agentkeeper.v1.ElectionService/Campaign)
print_response "Campaign (orch-2)" "$out"
assert_contains "Campaign: returns state" "leaderAgentId" "$out"

# Exactly one of the two agents should be leader
LEADER=$(echo "$out" | grep -o '"leaderAgentId": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')
if [[ "$LEADER" == "$ORCH_1" || "$LEADER" == "$ORCH_2" ]]; then
  ok "Election: one of the two agents is leader"
else
  fail "Election: expected one of orch-1 or orch-2 as leader" "got: $LEADER"
fi

# Campaign is idempotent — calling again returns same state, same leader
out2=$(grpc -d "{\"group\": \"orchestrator:pipeline-A\", \"agent_id\": \"$ORCH_1\"}" \
  agentkeeper.v1.ElectionService/Campaign)
LEADER2=$(echo "$out2" | grep -o '"leaderAgentId": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')
if [[ "$LEADER" == "$LEADER2" ]]; then
  ok "Campaign: idempotent — leader unchanged on repeat call"
else
  fail "Campaign: idempotent" "leader changed from $LEADER to $LEADER2"
fi

# Determine who is leader and who is standby, then resign the leader
if [[ "$LEADER" == "$ORCH_1" ]]; then
  STANDBY="$ORCH_2"
else
  STANDBY="$ORCH_1"
fi

out=$(grpc -d "{\"group\": \"orchestrator:pipeline-A\", \"agent_id\": \"$LEADER\"}" \
  agentkeeper.v1.ElectionService/Resign)
print_response "Resign (leader)" "$out"
assert_not_contains "Resign: no error" "Code:" "$out"

# After resign, standby should become the new leader
out=$(grpc -d "{\"group\": \"orchestrator:pipeline-A\", \"agent_id\": \"$STANDBY\"}" \
  agentkeeper.v1.ElectionService/Campaign)
print_response "Campaign (standby after resign)" "$out"
NEW_LEADER=$(echo "$out" | grep -o '"leaderAgentId": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')
if [[ "$NEW_LEADER" == "$STANDBY" ]]; then
  ok "Re-election: standby becomes leader after resign"
else
  fail "Re-election: standby becomes leader after resign" "got: $NEW_LEADER, expected: $STANDBY"
fi

# Register a third orchestrator and verify it does NOT unseat the current leader
out=$(grpc -d '{"card": {"name": "orch-3", "description": "Orchestrator 3", "version": "1.0.0", "tools": []}, "ttl_seconds": 30}' \
  agentkeeper.v1.RegistryService/Register)
ORCH_3=$(echo "$out" | grep -o '"agentId": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')

out=$(grpc -d "{\"group\": \"orchestrator:pipeline-A\", \"agent_id\": \"$ORCH_3\"}" \
  agentkeeper.v1.ElectionService/Campaign)
print_response "Campaign (orch-3 joins)" "$out"
AFTER_JOIN=$(echo "$out" | grep -o '"leaderAgentId": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')
if [[ "$AFTER_JOIN" == "$STANDBY" ]]; then
  ok "Stability: new candidate joining does not unseat current leader"
else
  fail "Stability: new candidate joining does not unseat current leader" "leader changed to: $AFTER_JOIN"
fi

# Agent death triggers re-election — deregister the current leader
out=$(grpc -d "{\"agent_id\": \"$STANDBY\"}" agentkeeper.v1.RegistryService/Deregister)
print_response "Deregister (current leader)" "$out"
sleep 1

# orch-3 should now be leader
out=$(grpc -d "{\"group\": \"orchestrator:pipeline-A\", \"agent_id\": \"$ORCH_3\"}" \
  agentkeeper.v1.ElectionService/Campaign)
print_response "Campaign (orch-3 after leader death)" "$out"
FINAL_LEADER=$(echo "$out" | grep -o '"leaderAgentId": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')
if [[ "$FINAL_LEADER" == "$ORCH_3" ]]; then
  ok "Agent death: re-election fires and remaining candidate becomes leader"
else
  fail "Agent death: re-election fires and remaining candidate becomes leader" "got: $FINAL_LEADER, expected: $ORCH_3"
fi

echo ""

# ── Phase 7: capability index ─────────────────────────────────────────────────

echo "Phase 7 — Capability Index"

# Register two agents with clearly different descriptions and tools
out=$(grpc -d '{
  "card": {
    "name": "web-agent",
    "description": "Browses the web fetches URLs scrapes HTML pages",
    "version": "1.0.0",
    "tools": ["browser", "http_client"]
  },
  "ttl_seconds": 30
}' agentkeeper.v1.RegistryService/Register)
WEB_AGENT=$(echo "$out" | grep -o '"agentId": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')

out=$(grpc -d '{
  "card": {
    "name": "sql-agent",
    "description": "Runs SQL queries reads database tables executes reports",
    "version": "1.0.0",
    "tools": ["sql_runner", "db_connector"]
  },
  "ttl_seconds": 30
}' agentkeeper.v1.RegistryService/Register)
SQL_AGENT=$(echo "$out" | grep -o '"agentId": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')

# Query matching the web agent — it should appear first
out=$(grpc -d '{"query": "browse web pages fetch URLs", "limit": 10}' \
  agentkeeper.v1.RegistryService/Find)
print_response "Find (query: browse web)" "$out"
FIRST=$(echo "$out" | grep -o '"name": *"[^"]*"' | head -1 | grep -o '"[^"]*"$' | tr -d '"')
if [[ "$FIRST" == "web-agent" ]]; then
  ok "Semantic search: web query returns web-agent first"
else
  fail "Semantic search: web query returns web-agent first" "got first: $FIRST"
fi

# Query matching the sql agent — it should appear first
out=$(grpc -d '{"query": "run SQL queries against database", "limit": 10}' \
  agentkeeper.v1.RegistryService/Find)
print_response "Find (query: SQL database)" "$out"
FIRST=$(echo "$out" | grep -o '"name": *"[^"]*"' | head -1 | grep -o '"[^"]*"$' | tr -d '"')
if [[ "$FIRST" == "sql-agent" ]]; then
  ok "Semantic search: SQL query returns sql-agent first"
else
  fail "Semantic search: SQL query returns sql-agent first" "got first: $FIRST"
fi

# Tools hard-filter still applies even with a query — sql query + browser tool = no results
out=$(grpc -d '{"query": "run SQL queries", "tools": ["browser"], "limit": 10}' \
  agentkeeper.v1.RegistryService/Find)
print_response "Find (query: SQL, tools=[browser])" "$out"
assert_not_contains "Tools filter applies with query: sql-agent excluded" "sql-agent" "$out"
assert_contains     "Tools filter applies with query: web-agent included"  "web-agent"  "$out"

# No query — both agents returned (unranked)
out=$(grpc -d '{}' agentkeeper.v1.RegistryService/Find)
print_response "Find (no query, no filter)" "$out"
assert_contains "No-query find: web-agent present" "web-agent" "$out"
assert_contains "No-query find: sql-agent present" "sql-agent" "$out"

echo ""

# ── Phase 8: entitlements ─────────────────────────────────────────────────────

echo "Phase 8 — Entitlements"

# SetPolicy — allow orchestrator to call any tool
out=$(grpc -d '{
  "policy": {
    "id": "allow-orch-tools",
    "subject": "agent:orchestrator",
    "action": "call",
    "resource": "tool:*",
    "effect": "POLICY_EFFECT_ALLOW"
  }
}' agentkeeper.v1.EntitlementsService/SetPolicy)
print_response "SetPolicy (allow orchestrator → tool:*)" "$out"
assert_contains "SetPolicy: echoes policy id" "allow-orch-tools" "$out"

# SetPolicy — deny scraper from calling write tools
out=$(grpc -d '{
  "policy": {
    "id": "deny-scraper-write",
    "subject": "agent:scraper",
    "action": "call",
    "resource": "tool:write_file",
    "effect": "POLICY_EFFECT_DENY"
  }
}' agentkeeper.v1.EntitlementsService/SetPolicy)
print_response "SetPolicy (deny scraper → tool:write_file)" "$out"
assert_contains "SetPolicy: deny policy created" "deny-scraper-write" "$out"

# CheckPolicy — orchestrator calling a tool → allowed
out=$(grpc -d '{
  "subject": "agent:orchestrator",
  "action": "call",
  "resource": "tool:web_search"
}' agentkeeper.v1.EntitlementsService/CheckPolicy)
print_response "CheckPolicy (orchestrator → tool:web_search)" "$out"
assert_contains "CheckPolicy: orchestrator allowed for tool:web_search" '"allowed": true' "$out"

# CheckPolicy — scraper calling write_file → denied (explicit deny rule)
out=$(grpc -d '{
  "subject": "agent:scraper",
  "action": "call",
  "resource": "tool:write_file"
}' agentkeeper.v1.EntitlementsService/CheckPolicy)
print_response "CheckPolicy (scraper → tool:write_file)" "$out"
assert_not_contains "CheckPolicy: scraper denied for tool:write_file" '"allowed": true' "$out"
assert_contains     "CheckPolicy: reason mentions deny policy" "deny-scraper-write" "$out"

# CheckPolicy — unknown agent with no policy → default deny
out=$(grpc -d '{
  "subject": "agent:unknown",
  "action": "call",
  "resource": "tool:anything"
}' agentkeeper.v1.EntitlementsService/CheckPolicy)
print_response "CheckPolicy (unknown agent → default deny)" "$out"
assert_not_contains "CheckPolicy: unknown agent denied by default" '"allowed": true' "$out"
assert_contains     "CheckPolicy: reason mentions no matching policy" "no matching" "$out"

# DENY overrides ALLOW — add an allow for scraper on all tools, deny on write_file still wins
out=$(grpc -d '{
  "policy": {
    "id": "allow-scraper-tools",
    "subject": "agent:scraper",
    "action": "call",
    "resource": "tool:*",
    "effect": "POLICY_EFFECT_ALLOW"
  }
}' agentkeeper.v1.EntitlementsService/SetPolicy)
print_response "SetPolicy (allow scraper → tool:*)" "$out"

out=$(grpc -d '{
  "subject": "agent:scraper",
  "action": "call",
  "resource": "tool:write_file"
}' agentkeeper.v1.EntitlementsService/CheckPolicy)
print_response "CheckPolicy (scraper → write_file with both allow:* and deny)" "$out"
assert_not_contains "CheckPolicy: deny overrides allow for write_file" '"allowed": true' "$out"

# Scraper can call other tools (allow:* applies, no deny)
out=$(grpc -d '{
  "subject": "agent:scraper",
  "action": "call",
  "resource": "tool:web_search"
}' agentkeeper.v1.EntitlementsService/CheckPolicy)
print_response "CheckPolicy (scraper → tool:web_search)" "$out"
assert_contains "CheckPolicy: scraper allowed for tool:web_search" '"allowed": true' "$out"

# ListPolicies — all policies
out=$(grpc -d '{}' agentkeeper.v1.EntitlementsService/ListPolicies)
print_response "ListPolicies (all)" "$out"
assert_contains "ListPolicies: contains allow-orch-tools"    "allow-orch-tools"    "$out"
assert_contains "ListPolicies: contains deny-scraper-write"  "deny-scraper-write"  "$out"
assert_contains "ListPolicies: contains allow-scraper-tools" "allow-scraper-tools" "$out"

# ListPolicies — subject prefix filter
out=$(grpc -d '{"subject_prefix": "agent:scraper"}' agentkeeper.v1.EntitlementsService/ListPolicies)
print_response "ListPolicies (subject_prefix=agent:scraper)" "$out"
assert_contains     "ListPolicies: scraper policies present"      "agent:scraper"     "$out"
assert_not_contains "ListPolicies: orchestrator policy excluded"  "agent:orchestrator" "$out"

# DeletePolicy
out=$(grpc -d '{"id": "allow-scraper-tools"}' agentkeeper.v1.EntitlementsService/DeletePolicy)
print_response "DeletePolicy (allow-scraper-tools)" "$out"
assert_not_contains "DeletePolicy: no error" "Code:" "$out"

# After delete, scraper loses the allow:* → write_file is still denied, web_search now default-denied
out=$(grpc -d '{
  "subject": "agent:scraper",
  "action": "call",
  "resource": "tool:web_search"
}' agentkeeper.v1.EntitlementsService/CheckPolicy)
print_response "CheckPolicy (scraper → web_search after delete)" "$out"
assert_not_contains "CheckPolicy: scraper default-denied after allow policy deleted" '"allowed": true' "$out"

# DeletePolicy — non-existent id returns NOT_FOUND
out=$(grpc -d '{"id": "does-not-exist"}' agentkeeper.v1.EntitlementsService/DeletePolicy)
print_response "DeletePolicy (non-existent)" "$out"
assert_contains "DeletePolicy: NOT_FOUND for missing id" "NotFound" "$out"

echo ""

# ── Phase 11: Observability ───────────────────────────────────────────────────

echo "Phase 11 — Observability"

out=$(curl -s -o /dev/null -w "%{http_code}" http://localhost:9090/healthz)
if [[ "$out" == "200" ]]; then
  ok "/healthz returns 200"
else
  fail "/healthz returns 200" "got HTTP $out"
fi

out=$(curl -s http://localhost:9090/healthz)
assert_contains "/healthz body is 'ok'" "ok" "$out"

out=$(curl -s http://localhost:9090/metrics)
assert_contains "/metrics: agents gauge present"  "agentkeeper_agents_alive"  "$out"
assert_contains "/metrics: leases gauge present"  "agentkeeper_leases_active" "$out"
assert_contains "/metrics: rpc counter present"   "agentkeeper_rpc_total"     "$out"

out=$(curl -s -o /dev/null -w "%{http_code}" http://localhost:9090/)
if [[ "$out" == "200" ]]; then
  ok "dashboard returns 200"
else
  fail "dashboard returns 200" "got HTTP $out"
fi

out=$(curl -s http://localhost:9090/)
assert_contains "dashboard: contains agents alive" "Agents alive" "$out"
assert_contains "dashboard: contains leases active" "Leases active" "$out"

echo ""

# ── Phase 12: Task Service ────────────────────────────────────────────────────

echo "Phase 12 — Task Service"

# Register an agent with sql_runner so it can claim tool-gated tasks
TASK_AGENT=$(grpc -d '{
  "card": {"name": "task-agent", "description": "Task runner", "version": "1.0.0", "tools": ["sql_runner"]},
  "ttl_seconds": 60
}' agentkeeper.v1.RegistryService/Register | grep -o '"agentId": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')

# ── Create + Claim + Complete ─────────────────────────────────────────────────

out=$(grpc -d '{"type": "report", "input": "cnVuIGl0"}' agentkeeper.v1.TaskService/CreateTask)
print_response "CreateTask (no required tools)" "$out"
assert_contains "CreateTask: returns task id" '"id"' "$out"
assert_contains "CreateTask: status PENDING"   "TASK_STATUS_PENDING" "$out"
TASK_ID=$(echo "$out" | grep -o '"id": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')

out=$(grpc -d "{\"task_id\": \"$TASK_ID\"}" agentkeeper.v1.TaskService/GetTask)
print_response "GetTask (before claim)" "$out"
assert_contains "GetTask: PENDING status" "TASK_STATUS_PENDING" "$out"

out=$(grpc -d "{\"agent_id\": \"$TASK_AGENT\"}" agentkeeper.v1.TaskService/ClaimTask)
print_response "ClaimTask" "$out"
assert_contains "ClaimTask: returns task"    '"id"'               "$out"
assert_contains "ClaimTask: status CLAIMED"  "TASK_STATUS_CLAIMED" "$out"
assert_contains "ClaimTask: agent recorded"  "$TASK_AGENT"        "$out"
CLAIMED_ID=$(echo "$out" | grep -o '"id": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')

out=$(grpc -d "{\"task_id\": \"$CLAIMED_ID\", \"agent_id\": \"$TASK_AGENT\", \"output\": \"ZG9uZQ==\"}" \
  agentkeeper.v1.TaskService/CompleteTask)
print_response "CompleteTask" "$out"
assert_not_contains "CompleteTask: no error" "Code:" "$out"

out=$(grpc -d "{\"task_id\": \"$CLAIMED_ID\"}" agentkeeper.v1.TaskService/GetTask)
print_response "GetTask (after complete)" "$out"
assert_contains "GetTask: COMPLETED status" "TASK_STATUS_COMPLETED" "$out"

# ── Retry flow: fail → requeue → fail again → DEAD ───────────────────────────
# Only one PENDING task at a time so ClaimTask is deterministic.

out=$(grpc -d '{"type": "flaky-job", "max_retries": 1}' agentkeeper.v1.TaskService/CreateTask)
print_response "CreateTask (flaky job, max_retries=1)" "$out"
FLAKY_ID=$(echo "$out" | grep -o '"id": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')

out=$(grpc -d "{\"agent_id\": \"$TASK_AGENT\"}" agentkeeper.v1.TaskService/ClaimTask)
print_response "ClaimTask (flaky job)" "$out"
assert_contains "ClaimTask: flaky job claimed" "TASK_STATUS_CLAIMED" "$out"
CLAIMED_FLAKY=$(echo "$out" | grep -o '"id": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')

out=$(grpc -d "{\"task_id\": \"$CLAIMED_FLAKY\", \"agent_id\": \"$TASK_AGENT\", \"reason\": \"timeout\"}" \
  agentkeeper.v1.TaskService/FailTask)
print_response "FailTask (attempt 1 of 2)" "$out"
assert_not_contains "FailTask: no error on attempt 1" "Code:" "$out"

out=$(grpc -d "{\"task_id\": \"$FLAKY_ID\"}" agentkeeper.v1.TaskService/GetTask)
print_response "GetTask (after fail — should be PENDING)" "$out"
assert_contains "GetTask: requeued to PENDING" "TASK_STATUS_PENDING" "$out"

out=$(grpc -d "{\"agent_id\": \"$TASK_AGENT\"}" agentkeeper.v1.TaskService/ClaimTask)
print_response "ClaimTask (flaky job retry)" "$out"
CLAIMED_FLAKY2=$(echo "$out" | grep -o '"id": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')

out=$(grpc -d "{\"task_id\": \"$CLAIMED_FLAKY2\", \"agent_id\": \"$TASK_AGENT\", \"reason\": \"timeout again\"}" \
  agentkeeper.v1.TaskService/FailTask)
print_response "FailTask (attempt 2 — max retries exhausted)" "$out"
assert_not_contains "FailTask: no error on attempt 2" "Code:" "$out"

out=$(grpc -d "{\"task_id\": \"$FLAKY_ID\"}" agentkeeper.v1.TaskService/GetTask)
print_response "GetTask (after second fail — should be DEAD)" "$out"
assert_contains "GetTask: DEAD after max retries" "TASK_STATUS_DEAD" "$out"

# ── Tool-gated task (created last so it stays PENDING) ───────────────────────

out=$(grpc -d '{"type": "sql-job", "input": "U0VMRUNUIDEr", "required_tools": ["sql_runner"]}' \
  agentkeeper.v1.TaskService/CreateTask)
print_response "CreateTask (requires sql_runner)" "$out"
TOOL_TASK_ID=$(echo "$out" | grep -o '"id": *"[^"]*"' | grep -o '"[^"]*"$' | tr -d '"')
assert_contains "CreateTask: tool-gated task created" '"id"' "$out"

# ── ListTasks ─────────────────────────────────────────────────────────────────

out=$(grpc -d '{}' agentkeeper.v1.TaskService/ListTasks)
print_response "ListTasks (all)" "$out"
assert_contains "ListTasks: completed task present" "TASK_STATUS_COMPLETED" "$out"
assert_contains "ListTasks: dead task present"      "TASK_STATUS_DEAD"      "$out"
assert_contains "ListTasks: pending task present"   "TASK_STATUS_PENDING"   "$out"

out=$(grpc -d '{"status": "TASK_STATUS_PENDING"}' agentkeeper.v1.TaskService/ListTasks)
print_response "ListTasks (PENDING filter)" "$out"
assert_contains     "ListTasks: sql-job is pending"         "$TOOL_TASK_ID" "$out"
assert_not_contains "ListTasks: completed task excluded"    "TASK_STATUS_COMPLETED" "$out"

# ── Dashboard ─────────────────────────────────────────────────────────────────

out=$(curl -s http://localhost:9090/)
assert_contains "dashboard: tasks table present" "Tasks" "$out"

echo ""

# ── Summary ───────────────────────────────────────────────────────────────────

echo "Results: $PASS passed, $FAIL failed"
if [[ $FAIL -gt 0 ]]; then
  exit 1
fi
