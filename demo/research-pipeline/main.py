"""
Research Pipeline — multi-agent web research powered by AgentKeeper.

Usage:
    uv run main.py "Compare the business models of Stripe and Adyen"

Requires .env with ANTHROPIC_API_KEY and TAVILY_API_KEY.
Dashboard live at http://localhost:9090 while running.
"""

import sys
import threading

from dotenv import load_dotenv

from agentkeeper import AgentKeeperClient

from agents import orchestrator, scrape_agent, search_agent, synthesizer

load_dotenv()


def main() -> None:
    question = " ".join(sys.argv[1:]).strip()
    if not question:
        question = "Compare the business models of Stripe and Adyen"

    print(f"\n{'='*60}")
    print(f"Research pipeline starting")
    print(f"Question: {question}")
    print(f"Dashboard: http://localhost:9090")
    print(f"{'='*60}\n")

    stop = threading.Event()

    with AgentKeeperClient.embedded() as client:
        workers = [
            threading.Thread(target=search_agent.run, args=(client, stop, 0), daemon=True),
            threading.Thread(target=search_agent.run, args=(client, stop, 1), daemon=True),
            threading.Thread(target=search_agent.run, args=(client, stop, 2), daemon=True),
            threading.Thread(target=scrape_agent.run, args=(client, stop, 0), daemon=True),
            threading.Thread(target=scrape_agent.run, args=(client, stop, 1), daemon=True),
            threading.Thread(target=scrape_agent.run, args=(client, stop, 2), daemon=True),
            threading.Thread(target=synthesizer.run, args=(client, stop), daemon=True),
        ]
        for w in workers:
            w.start()

        answer = orchestrator.run(client, question)
        stop.set()

    print(f"\n{'='*60}")
    print(answer)
    print(f"{'='*60}\n")


if __name__ == "__main__":
    main()
