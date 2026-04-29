import json
import os
import threading

from tavily import TavilyClient

from agentkeeper import AgentKeeperClient


def run(client: AgentKeeperClient, stop: threading.Event, instance: int = 0) -> None:
    tavily = TavilyClient(api_key=os.environ["TAVILY_API_KEY"])

    with client.register(
        f"search-agent-{instance}",
        "Searches the web for relevant sources",
        "1.0.0",
        tools=["search"],
    ) as agent:
        while not stop.is_set():
            try:
                task = client.claim_task(agent.agent_id)
            except Exception:
                break
            if stop.is_set():
                break

            payload = json.loads(task.input)
            query = payload["query"]
            print(f"  [search-{instance}] searching: {query}")

            try:
                resp = tavily.search(query, max_results=4)
                results = [
                    {"url": r["url"], "snippet": r.get("content", "")[:500]}
                    for r in resp.get("results", [])
                ]
                client.complete_task(
                    task.id,
                    agent.agent_id,
                    json.dumps({"results": results}).encode(),
                )
                print(f"  [search-{instance}] done — {len(results)} results")
            except Exception as e:
                client.fail_task(task.id, agent.agent_id, str(e))
                print(f"  [search-{instance}] failed: {e}")
