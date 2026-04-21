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

# ── Summary ───────────────────────────────────────────────────────────────────

echo "Results: $PASS passed, $FAIL failed"
if [[ $FAIL -gt 0 ]]; then
  exit 1
fi
