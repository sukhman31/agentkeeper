"""
Embedded mode tests.

These tests start their own daemon subprocess — no external daemon required.
Run with: cd sdk/python && uv run pytest tests/test_embedded.py -v
"""

import pytest

from agentkeeper import AgentKeeperClient, AgentStatus


def test_embedded_starts_and_stops():
    client = AgentKeeperClient.embedded()
    try:
        # daemon is running — basic operation works
        with client.register("embedded-test", "Embedded mode test", "1.0.0") as agent:
            info = client.get_agent(agent.agent_id)
            assert info.status == AgentStatus.ALIVE
    finally:
        client.close()


def test_embedded_context_manager():
    with AgentKeeperClient.embedded() as client:
        with client.register("embedded-ctx", "Context manager test", "1.0.0") as agent:
            assert agent.agent_id


def test_embedded_uses_free_port():
    # two embedded clients can run simultaneously on different ports
    with AgentKeeperClient.embedded() as c1:
        with AgentKeeperClient.embedded() as c2:
            with c1.register("agent-on-c1", "Client 1 agent", "1.0.0") as a1:
                with c2.register("agent-on-c2", "Client 2 agent", "1.0.0") as a2:
                    # each daemon is isolated — agents don't cross over
                    results_c1 = c1.find()
                    results_c2 = c2.find()
                    names_c1 = [r.card.name for r in results_c1]
                    names_c2 = [r.card.name for r in results_c2]
                    assert "agent-on-c1" in names_c1
                    assert "agent-on-c1" not in names_c2
                    assert "agent-on-c2" in names_c2
                    assert "agent-on-c2" not in names_c1


def test_embedded_explicit_port():
    import socket
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]

    with AgentKeeperClient.embedded(port=port) as client:
        with client.register("explicit-port-agent", "Explicit port test", "1.0.0") as agent:
            info = client.get_agent(agent.agent_id)
            assert info.status == AgentStatus.ALIVE


def test_embedded_daemon_stops_on_close():
    import socket
    client = AgentKeeperClient.embedded()
    port = client._daemon.port
    client.close()

    # port should no longer be accepting connections (refused or timed out)
    with pytest.raises(OSError):
        with socket.create_connection(("127.0.0.1", port), timeout=1):
            pass
