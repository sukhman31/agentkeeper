import json
import os
import threading

import anthropic

from agentkeeper import AgentKeeperClient

_SYSTEM = """\
You are a research analyst. You will be given a question and a set of web sources.
Write a thorough, well-structured answer based strictly on the provided sources.
Use markdown. Cite sources inline as [1], [2], etc. End with a Sources section."""


def run(client: AgentKeeperClient, stop: threading.Event) -> None:
    llm = anthropic.Anthropic(api_key=os.environ["ANTHROPIC_API_KEY"])

    with client.register(
        "synthesizer",
        "Synthesizes research into a final answer using Claude",
        "1.0.0",
        tools=["synthesizer"],
    ) as agent:
        while not stop.is_set():
            task = client.claim_task(agent.agent_id)
            if stop.is_set():
                break

            payload = json.loads(task.input)
            question = payload["question"]
            sources = payload["sources"]
            print(f"  [synthesizer] writing answer for: {question[:60]}...")

            try:
                sources_text = "\n\n".join(
                    f"[{i+1}] {s['url']}\n{s['content']}"
                    for i, s in enumerate(sources)
                )
                user_msg = f"Question: {question}\n\nSources:\n{sources_text}"

                resp = llm.messages.create(
                    model="claude-3-5-sonnet-20241022",
                    max_tokens=2048,
                    system=_SYSTEM,
                    messages=[{"role": "user", "content": user_msg}],
                )
                answer = resp.content[0].text
                client.complete_task(
                    task.id,
                    agent.agent_id,
                    json.dumps({"answer": answer}).encode(),
                )
                print("  [synthesizer] done")
            except Exception as e:
                client.fail_task(task.id, agent.agent_id, str(e))
                print(f"  [synthesizer] failed: {e}")
