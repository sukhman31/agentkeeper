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

# ── Summary ───────────────────────────────────────────────────────────────────

echo "Results: $PASS passed, $FAIL failed"
if [[ $FAIL -gt 0 ]]; then
  exit 1
fi
