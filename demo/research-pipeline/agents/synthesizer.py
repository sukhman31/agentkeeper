import json
import os
import threading

from groq import Groq

from agentkeeper import AgentKeeperClient

_MODEL = "llama-3.3-70b-versatile"
_SYSTEM = """\
You are a research analyst. You will be given a question and a set of web sources.
Write a thorough, well-structured answer based strictly on the provided sources.
Use markdown. Cite sources inline as [1], [2], etc. End with a Sources section."""


def run(client: AgentKeeperClient, stop: threading.Event) -> None:
    llm = Groq(api_key=os.environ["GROQ_API_KEY"])

    with client.register(
        "synthesizer",
        "Synthesizes research into a final answer using Groq",
        "1.0.0",
        tools=["synthesizer"],
    ) as agent:
        while not stop.is_set():
            try:
                task = client.claim_task(agent.agent_id)
            except Exception:
                break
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

                resp = llm.chat.completions.create(
                    model=_MODEL,
                    messages=[
                        {"role": "system", "content": _SYSTEM},
                        {"role": "user", "content": user_msg},
                    ],
                )
                answer = resp.choices[0].message.content
                client.complete_task(
                    task.id,
                    agent.agent_id,
                    json.dumps({"answer": answer}).encode(),
                )
                print("  [synthesizer] done")
            except Exception as e:
                client.fail_task(task.id, agent.agent_id, str(e))
                print(f"  [synthesizer] failed: {e}")
