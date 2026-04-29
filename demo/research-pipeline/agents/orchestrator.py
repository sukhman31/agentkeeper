import json
import os
import time

from groq import Groq

from agentkeeper import AgentKeeperClient, TaskStatus

_MAX_WAIT = 120
_MODEL = "llama-3.3-70b-versatile"


def _generate_queries(llm: Groq, question: str) -> list[str]:
    resp = llm.chat.completions.create(
        model=_MODEL,
        messages=[
            {
                "role": "user",
                "content": (
                    f"Generate exactly 3 focused web search queries to research this question:\n\n"
                    f"{question}\n\n"
                    f"Return only a JSON array of 3 strings, nothing else."
                ),
            }
        ],
        temperature=0,
    )
    return json.loads(resp.choices[0].message.content)


def _wait(client: AgentKeeperClient, task_ids: list[str]) -> list:
    deadline = time.time() + _MAX_WAIT
    remaining = set(task_ids)
    done: dict[str, object] = {}

    while remaining and time.time() < deadline:
        for tid in list(remaining):
            t = client.get_task(tid)
            if t.status == TaskStatus.COMPLETED:
                done[tid] = t
                remaining.discard(tid)
            elif t.status == TaskStatus.DEAD:
                remaining.discard(tid)
        if remaining:
            time.sleep(1)

    return [done[tid] for tid in task_ids if tid in done]


def run(client: AgentKeeperClient, question: str) -> str:
    llm = Groq(api_key=os.environ["GROQ_API_KEY"])

    with client.register("orchestrator", "Research orchestrator", "1.0.0") as agent:
        client.campaign("research-pipeline", agent.agent_id)

        # ── Phase 1: search ───────────────────────────────────────────────────
        print("\n[orchestrator] generating search queries...")
        queries = _generate_queries(llm, question)
        for q in queries:
            print(f"  • {q}")

        search_ids = []
        for q in queries:
            t = client.create_task(
                "search",
                json.dumps({"query": q}).encode(),
                required_tools=["search"],
                max_retries=1,
            )
            search_ids.append(t.id)

        print(f"\n[orchestrator] waiting for {len(search_ids)} search tasks...")
        search_results = _wait(client, search_ids)

        urls: list[str] = []
        for t in search_results:
            data = json.loads(t.output)
            for r in data.get("results", [])[:2]:
                if r["url"] not in urls:
                    urls.append(r["url"])
        urls = urls[:6]

        # ── Phase 2: scrape ───────────────────────────────────────────────────
        print(f"\n[orchestrator] scraping {len(urls)} pages...")
        scrape_ids = []
        for url in urls:
            t = client.create_task(
                "scrape",
                json.dumps({"url": url}).encode(),
                required_tools=["browser"],
                max_retries=1,
            )
            scrape_ids.append(t.id)

        scrape_results = _wait(client, scrape_ids)

        sources = []
        for t in scrape_results:
            data = json.loads(t.output)
            if data.get("content"):
                sources.append({"url": data["url"], "content": data["content"]})

        # ── Phase 3: synthesize ───────────────────────────────────────────────
        print(f"\n[orchestrator] synthesizing from {len(sources)} sources...")
        synth = client.create_task(
            "synthesize",
            json.dumps({"question": question, "sources": sources}).encode(),
            required_tools=["synthesizer"],
        )

        results = _wait(client, [synth.id])
        if not results:
            return "Synthesis failed — check logs."

        data = json.loads(results[0].output)
        return data["answer"]
