# Research Pipeline — AgentKeeper Demo

A working multi-agent web research system. Ask any question; the pipeline searches the web, scrapes relevant pages, and produces a cited markdown answer — all coordinated through AgentKeeper.

```
uv run main.py "Compare the business models of Stripe and Adyen"
```

---

## How it works

The pipeline is made up of **8 agents** running concurrently in a single Python process. They share one embedded AgentKeeper daemon that coordinates task assignment, exclusive leases, and failure recovery.

```
main.py starts the embedded daemon, then:

  Orchestrator (main thread)
      │
      ├─ Phase 1: generates 3 search queries via Groq LLM
      │   └─ creates 3 "search" tasks in AgentKeeper
      │
      │   search-agent-0 ──┐
      │   search-agent-1 ──┼─ each claims one task, calls Tavily, returns URLs
      │   search-agent-2 ──┘
      │
      ├─ Phase 2: collects URLs, creates one "scrape" task per URL
      │
      │   scrape-agent-0 ──┐
      │   scrape-agent-1 ──┼─ each claims one task, fetches and extracts text
      │   scrape-agent-2 ──┘
      │
      └─ Phase 3: creates one "synthesize" task with all source text
          │
          synthesizer ──── writes a cited markdown answer via Groq LLM
```

Each agent is a worker loop running in a background thread. The orchestrator creates tasks and polls `get_task()` until they reach `COMPLETED`. If an agent crashes or times out, AgentKeeper automatically requeues the task.

---

## File structure

```
demo/research-pipeline/
├── main.py                 ← entry point; starts daemon + all worker threads
├── agents/
│   ├── orchestrator.py     ← drives the 3-phase pipeline
│   ├── search_agent.py     ← searches the web via Tavily
│   ├── scrape_agent.py     ← fetches and extracts text from web pages
│   └── synthesizer.py      ← writes the final answer via Groq LLM
├── .env.example            ← copy to .env and fill in your keys
└── pyproject.toml
```

---

## The agents

### Orchestrator (`agents/orchestrator.py`)

The orchestrator is not a worker — it runs in the main thread and drives the whole pipeline. It does not loop waiting for tasks; instead it creates tasks and waits for them to complete.

**How it uses the SDK:**

```python
# Registers itself so it appears on the dashboard
with client.register("orchestrator", "Research orchestrator", "1.0.0") as agent:

    # Calls campaign() to mark itself as the pipeline leader.
    # In a multi-instance setup, only one orchestrator would be active.
    client.campaign("research-pipeline", agent.agent_id)

    # Creates tasks with a type and a binary payload (JSON-encoded).
    # required_tools ensures only agents that declared "search" can claim this.
    task = client.create_task(
        "search",
        json.dumps({"query": q}).encode(),
        required_tools=["search"],
        max_retries=1,
    )

    # Polls get_task() until status is COMPLETED or DEAD.
    # The _wait() helper does this with a timeout.
    completed = _wait(client, [task.id])

    # Reads the output payload written by the agent that completed the task.
    data = json.loads(completed[0].output)
```

The orchestrator repeats this pattern for all three phases. It never claims tasks — it only creates them and reads their results.

---

### Search Agent (`agents/search_agent.py`)

Three instances of this agent run in parallel (`search-agent-0`, `search-agent-1`, `search-agent-2`). Each loops indefinitely, claiming and completing search tasks.

**How it uses the SDK:**

```python
with client.register(
    f"search-agent-{instance}",
    "Searches the web for relevant sources",
    "1.0.0",
    tools=["search"],          # declares the "search" tool
) as agent:
    while not stop.is_set():
        # claim_task() blocks until a PENDING task with required_tools=["search"]
        # is available. AgentKeeper guarantees only one agent gets each task.
        try:
            task = client.claim_task(agent.agent_id)
        except Exception:
            break

        payload = json.loads(task.input)   # {"query": "..."}

        try:
            resp = tavily.search(payload["query"], max_results=4)

            # complete_task() marks the task COMPLETED and stores the output.
            # The orchestrator reads this output via get_task().
            client.complete_task(
                task.id,
                agent.agent_id,
                json.dumps({"results": results}).encode(),
            )
        except Exception as e:
            # fail_task() either requeues (if retries remain) or marks DEAD.
            # The orchestrator set max_retries=1, so one retry is allowed.
            client.fail_task(task.id, agent.agent_id, str(e))
```

The `tools=["search"]` declaration is the key: `claim_task()` will only hand this agent tasks whose `required_tools` are a subset of `["search"]`. A scrape task (`required_tools=["browser"]`) will never be claimed by a search agent.

---

### Scrape Agent (`agents/scrape_agent.py`)

Three instances run in parallel (`scrape-agent-0`, `scrape-agent-1`, `scrape-agent-2`). Each fetches a web page and extracts readable text.

**How it uses the SDK:**

```python
with client.register(
    f"scrape-agent-{instance}",
    "Fetches and extracts text from web pages",
    "1.0.0",
    tools=["browser"],         # declares the "browser" tool
) as agent:
    while not stop.is_set():
        try:
            task = client.claim_task(agent.agent_id)
        except Exception:
            break

        url = json.loads(task.input)["url"]

        try:
            content = _fetch(url)  # httpx + BeautifulSoup, capped at 4000 chars
            client.complete_task(
                task.id,
                agent.agent_id,
                json.dumps({"url": url, "content": content}).encode(),
            )
        except Exception as e:
            client.fail_task(task.id, agent.agent_id, str(e))
```

The scraper uses `httpx` and `BeautifulSoup` — no browser process, just clean HTTP. Script, style, nav, and footer tags are stripped before text is extracted.

---

### Synthesizer (`agents/synthesizer.py`)

One instance runs in a background thread. It waits for a single "synthesize" task that contains the question and all scraped sources.

**How it uses the SDK:**

```python
with client.register(
    "synthesizer",
    "Synthesizes research into a final answer using Groq",
    "1.0.0",
    tools=["synthesizer"],     # declares the "synthesizer" tool
) as agent:
    while not stop.is_set():
        try:
            task = client.claim_task(agent.agent_id)
        except Exception:
            break

        payload = json.loads(task.input)
        question = payload["question"]
        sources  = payload["sources"]   # list of {url, content}

        try:
            # Calls Groq with a system prompt and all sources as context.
            resp = llm.chat.completions.create(
                model="llama-3.3-70b-versatile",
                messages=[
                    {"role": "system", "content": _SYSTEM},
                    {"role": "user",   "content": build_prompt(question, sources)},
                ],
            )
            client.complete_task(
                task.id,
                agent.agent_id,
                json.dumps({"answer": resp.choices[0].message.content}).encode(),
            )
        except Exception as e:
            client.fail_task(task.id, agent.agent_id, str(e))
```

---

## What AgentKeeper is doing

Things that would require custom code without AgentKeeper:

**Exclusive task assignment** — `claim_task()` is atomic. Even with three scrape agents all blocking on `claim_task()` at the same moment, each URL goes to exactly one agent. No duplicate fetches.

**Crash recovery** — if a scrape agent's process dies mid-fetch, its lease expires. AgentKeeper fires `lease.expired` on the event bus, the task manager requeues the task to `PENDING`, and another agent picks it up automatically.

**Tool routing** — a search agent only ever sees search tasks; a scrape agent only sees scrape tasks. This is enforced by the daemon, not by the agents themselves.

**Dashboard** — the daemon tracks every task through `PENDING → CLAIMED → COMPLETED` and exposes it at `http://localhost:9090`.

---

## Setup

**1. Get API keys**

| Key | Where to get it | Free tier |
|---|---|---|
| `GROQ_API_KEY` | https://console.groq.com → API Keys | Yes, no credit card |
| `TAVILY_API_KEY` | https://app.tavily.com | 1,000 searches/month |

**2. Build the daemon**

```bash
cd ../../daemon
go build ./cmd/agentkeeper
```

**3. Configure**

```bash
cd demo/research-pipeline
cp .env.example .env
```

Edit `.env`:

```
GROQ_API_KEY=gsk_...
TAVILY_API_KEY=tvly-...
AGENTKEEPER_BIN=../../daemon/agentkeeper.exe   # or agentkeeper on Linux/macOS
```

**4. Install dependencies**

```bash
uv sync
```

**5. Run**

```bash
uv run main.py "What are the latest developments in fusion energy?"
```

---

## Dashboard

While the pipeline is running, open **http://localhost:9090**. You'll see:

- **Agents** — all 8 agents appear as `ALIVE` as soon as they register
- **Leases** — active leases show which agent is currently holding which task
- **Tasks** — each task moves from `PENDING` → `CLAIMED` → `COMPLETED` in real time

The pipeline runs for roughly 20–60 seconds depending on network speed. Open the dashboard immediately after starting to watch it in action.

---

## Extending the demo

Some ideas for what to build on top of this:

- **Add a reranking agent** — after scraping, score each source for relevance before synthesizing
- **Parallel synthesis** — create multiple synthesis tasks with different prompts and merge the answers
- **Persistence** — pass `data_dir` to `AgentKeeperClient.embedded()` to keep task history across runs
- **Entitlements** — use `client.set_policy()` to restrict which agents can call which tools
- **Multiple pipelines** — run two research questions concurrently; the worker pools are shared automatically
