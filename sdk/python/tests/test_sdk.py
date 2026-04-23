"""
End-to-end SDK smoke test.

Requires a running AgentKeeper daemon on localhost:7070.
Start it with: make build && ./daemon/agentkeeper
Run with:      cd sdk/python && uv run pytest tests/test_sdk.py -v
"""

import time
import pytest

from agentkeeper import (
    AgentKeeperClient,
    AgentStatus,
    PolicyEffect,
    WatchEvent,
)


@pytest.fixture(scope="module")
def client():
    with AgentKeeperClient(host="localhost", port=7070) as c:
        yield c


# ── Registry ──────────────────────────────────────────────────────────────────

def test_register_returns_agent_id(client):
    with client.register("sdk-test-agent", "Test agent for SDK smoke", "1.0.0",
                         tools=["browser"]) as agent:
        assert agent.agent_id
        assert len(agent.agent_id) == 32


def test_get_agent_alive(client):
    with client.register("sdk-get-test", "GetAgent test", "1.0.0") as agent:
        info = client.get_agent(agent.agent_id)
        assert info.agent_id == agent.agent_id
        assert info.card.name == "sdk-get-test"
        assert info.status == AgentStatus.ALIVE


def test_deregister_marks_dead(client):
    with client.register("sdk-dereg-test", "Deregister test", "1.0.0") as agent:
        aid = agent.agent_id

    info = client.get_agent(aid)
    assert info.status == AgentStatus.DEAD


def test_find_returns_alive_agents(client):
    with client.register("sdk-find-web", "Browses web pages fetches URLs", "1.0.0",
                         tools=["browser", "http_client"]) as web_agent:
        with client.register("sdk-find-sql", "Runs SQL queries reads database", "1.0.0",
                             tools=["sql_runner"]) as sql_agent:

            # tool hard filter
            results = client.find(tools=["browser"])
            names = [r.card.name for r in results]
            assert "sdk-find-web" in names
            assert "sdk-find-sql" not in names

            # semantic ranking — web query should return web agent first
            results = client.find(query="browse web pages fetch URLs", limit=10)
            web_first = next((r for r in results if r.card.name == "sdk-find-web"), None)
            sql_found = next((r for r in results if r.card.name == "sdk-find-sql"), None)
            assert web_first is not None
            assert sql_found is not None
            assert results.index(web_first) < results.index(sql_found)


# ── Lease ─────────────────────────────────────────────────────────────────────

def test_acquire_lease_returns_handle(client):
    with client.register("sdk-lease-holder", "Lease test", "1.0.0") as agent:
        lease = client.acquire_lease("sdk-task:1", agent.agent_id, ttl=60)
        assert lease is not None
        assert lease.lease.task_id == "sdk-task:1"
        assert lease.lease.token > 0
        lease.release()


def test_acquire_lease_exclusive(client):
    with client.register("sdk-lease-a", "Agent A", "1.0.0") as agent_a:
        with client.register("sdk-lease-b", "Agent B", "1.0.0") as agent_b:
            lease_a = client.acquire_lease("sdk-task:exclusive", agent_a.agent_id)
            assert lease_a is not None

            lease_b = client.acquire_lease("sdk-task:exclusive", agent_b.agent_id)
            assert lease_b is None  # already held by agent_a

            lease_a.release()

            # now agent_b can acquire it
            lease_b = client.acquire_lease("sdk-task:exclusive", agent_b.agent_id)
            assert lease_b is not None
            lease_b.release()


def test_lease_context_manager_releases(client):
    with client.register("sdk-lease-ctx", "Context manager test", "1.0.0") as agent:
        with client.acquire_lease("sdk-task:ctx", agent.agent_id) as lease:
            assert lease.lease.holder_agent_id == agent.agent_id

        # lease released on exit — another agent can now acquire it
        with client.register("sdk-lease-ctx2", "Second agent", "1.0.0") as agent2:
            lease2 = client.acquire_lease("sdk-task:ctx", agent2.agent_id)
            assert lease2 is not None
            lease2.release()


# ── Election ──────────────────────────────────────────────────────────────────

def test_campaign_returns_leader(client):
    with client.register("sdk-orch-1", "Orchestrator 1", "1.0.0") as orch1:
        with client.register("sdk-orch-2", "Orchestrator 2", "1.0.0") as orch2:
            state1 = client.campaign("sdk-test-group", orch1.agent_id)
            state2 = client.campaign("sdk-test-group", orch2.agent_id)

            assert state1.group == "sdk-test-group"
            assert state1.leader_agent_id in (orch1.agent_id, orch2.agent_id)
            # leader is stable — same after second campaign
            assert state1.leader_agent_id == state2.leader_agent_id


def test_resign_triggers_reelection(client):
    with client.register("sdk-orch-a", "Orchestrator A", "1.0.0") as orch_a:
        with client.register("sdk-orch-b", "Orchestrator B", "1.0.0") as orch_b:
            client.campaign("sdk-resign-group", orch_a.agent_id)
            state = client.campaign("sdk-resign-group", orch_b.agent_id)
            leader_id = state.leader_agent_id
            standby_id = orch_b.agent_id if leader_id == orch_a.agent_id else orch_a.agent_id

            client.resign("sdk-resign-group", leader_id)

            new_state = client.campaign("sdk-resign-group", standby_id)
            assert new_state.leader_agent_id == standby_id
            assert new_state.term > state.term


# ── Entitlements ──────────────────────────────────────────────────────────────

def test_set_and_check_allow_policy(client):
    client.set_policy("sdk-allow-orch", "agent:sdk-orch", "call", "tool:*",
                      PolicyEffect.ALLOW)
    result = client.check_policy("agent:sdk-orch", "call", "tool:web_search")
    assert result.allowed
    assert "sdk-allow-orch" in result.reason
    client.delete_policy("sdk-allow-orch")


def test_deny_overrides_allow(client):
    client.set_policy("sdk-allow-all", "agent:sdk-scraper", "call", "tool:*",
                      PolicyEffect.ALLOW)
    client.set_policy("sdk-deny-write", "agent:sdk-scraper", "call", "tool:write_file",
                      PolicyEffect.DENY)

    result = client.check_policy("agent:sdk-scraper", "call", "tool:write_file")
    assert not result.allowed
    assert "sdk-deny-write" in result.reason

    result = client.check_policy("agent:sdk-scraper", "call", "tool:web_search")
    assert result.allowed

    client.delete_policy("sdk-allow-all")
    client.delete_policy("sdk-deny-write")


def test_default_deny(client):
    result = client.check_policy("agent:no-policy-agent", "call", "tool:anything")
    assert not result.allowed
    assert "no matching" in result.reason


def test_list_policies_prefix_filter(client):
    client.set_policy("sdk-list-a", "agent:sdk-alpha", "call", "tool:*", PolicyEffect.ALLOW)
    client.set_policy("sdk-list-b", "agent:sdk-beta", "call", "tool:*", PolicyEffect.ALLOW)

    all_policies = client.list_policies()
    ids = [p.id for p in all_policies]
    assert "sdk-list-a" in ids
    assert "sdk-list-b" in ids

    filtered = client.list_policies(subject_prefix="agent:sdk-alpha")
    filtered_ids = [p.id for p in filtered]
    assert "sdk-list-a" in filtered_ids
    assert "sdk-list-b" not in filtered_ids

    client.delete_policy("sdk-list-a")
    client.delete_policy("sdk-list-b")


# ── Event Bus ─────────────────────────────────────────────────────────────────

def test_watch_receives_agent_registered(client):
    received: list[WatchEvent] = []

    with client.watch(["agent.registered"], received.append):
        with client.register("sdk-watch-agent", "Watch test agent", "1.0.0"):
            time.sleep(0.3)

    assert any(
        e.topic == "agent.registered"
        and isinstance(e.payload, __import__("agentkeeper").AgentInfo)
        and e.payload.card.name == "sdk-watch-agent"
        for e in received
    )


def test_watch_receives_agent_died(client):
    died: list[WatchEvent] = []

    with client.watch(["agent.died"], died.append):
        with client.register("sdk-watch-die", "Watch die test", "1.0.0") as agent:
            aid = agent.agent_id
        time.sleep(0.3)

    assert any(
        e.topic == "agent.died" and e.payload.agent_id == aid
        for e in died
    )


def test_watch_empty_topics_receives_all(client):
    received: list[WatchEvent] = []

    with client.watch([], received.append):
        with client.register("sdk-watch-all", "All topics test", "1.0.0"):
            time.sleep(0.3)

    topics = {e.topic for e in received}
    assert "agent.registered" in topics


def test_watch_election_receives_leader_changed(client):
    states = []

    with client.register("sdk-we-orch1", "Orchestrator 1", "1.0.0") as orch1:
        with client.register("sdk-we-orch2", "Orchestrator 2", "1.0.0") as orch2:
            with client.watch_election("sdk-watch-election-group", states.append):
                client.campaign("sdk-watch-election-group", orch1.agent_id)
                client.campaign("sdk-watch-election-group", orch2.agent_id)

                # resign the leader to trigger a leader.changed event
                initial = client.campaign("sdk-watch-election-group", orch1.agent_id)
                client.resign("sdk-watch-election-group", initial.leader_agent_id)
                time.sleep(0.3)

    assert len(states) >= 1
    assert all(s.group == "sdk-watch-election-group" for s in states)


def test_watch_subscription_cancel(client):
    received: list[WatchEvent] = []
    sub = client.watch(["agent."], received.append)
    sub.cancel()

    count_before = len(received)
    with client.register("sdk-after-cancel", "Post-cancel agent", "1.0.0"):
        time.sleep(0.2)

    assert len(received) == count_before
