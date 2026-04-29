import json
import threading

import httpx
from bs4 import BeautifulSoup

from agentkeeper import AgentKeeperClient

_HEADERS = {"User-Agent": "Mozilla/5.0 (research-pipeline/1.0)"}
_MAX_CHARS = 4000


def _fetch(url: str) -> str:
    resp = httpx.get(url, headers=_HEADERS, follow_redirects=True, timeout=10)
    resp.raise_for_status()
    soup = BeautifulSoup(resp.text, "html.parser")
    for tag in soup(["script", "style", "nav", "footer", "header"]):
        tag.decompose()
    text = " ".join(soup.get_text(" ", strip=True).split())
    return text[:_MAX_CHARS]


def run(client: AgentKeeperClient, stop: threading.Event, instance: int = 0) -> None:
    with client.register(
        f"scrape-agent-{instance}",
        "Fetches and extracts text from web pages",
        "1.0.0",
        tools=["browser"],
    ) as agent:
        while not stop.is_set():
            try:
                task = client.claim_task(agent.agent_id)
            except Exception:
                break
            if stop.is_set():
                break

            payload = json.loads(task.input)
            url = payload["url"]
            print(f"  [scrape-{instance}] fetching: {url}")

            try:
                content = _fetch(url)
                client.complete_task(
                    task.id,
                    agent.agent_id,
                    json.dumps({"url": url, "content": content}).encode(),
                )
                print(f"  [scrape-{instance}] done — {len(content)} chars")
            except Exception as e:
                client.fail_task(task.id, agent.agent_id, str(e))
                print(f"  [scrape-{instance}] failed: {e}")
