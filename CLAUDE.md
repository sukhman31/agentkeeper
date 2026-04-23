# AgentKeeper — Claude Code Rules

## Documentation
- Only three .md files are allowed in this repo: `DESIGN.md`, `SETUP.md`, and `sdk/python/README.md`.
- Never create any other .md file (no CHANGELOG.md, nothing else).
- Keep `DESIGN.md` updated whenever a design decision is made.
- Keep `SETUP.md` updated whenever a new tool, dependency, or step is required to run the project.
- Keep `sdk/python/README.md` updated whenever the public SDK surface changes.

## Scope
- No TypeScript SDK. Python SDK only (`sdk/python/`).
- Daemon is Go. Proto definitions live in `proto/agentkeeper/v1/`.
- Generated Go code goes to `daemon/gen/`. Generated Python code goes to `sdk/python/agentkeeper/v1/`.
- Never edit generated files manually.

## Python tooling
- Always use `uv` instead of `pip`. Never write `pip install` instructions or commands.
- The Python SDK lives in `sdk/python/` and has its own `uv`-managed venv at `sdk/python/.venv`.
- To install dependencies: `cd sdk/python && uv sync --group dev`.
- To run anything in the SDK venv: `uv run --project sdk/python <command>` or `cd sdk/python && uv run <command>`.
- To add a dependency: `cd sdk/python && uv add <package>`. For dev-only: `uv add --group dev <package>`.

## Code style
- No unnecessary comments — only comment where logic is non-obvious.
- No docstrings on functions that aren't part of the public SDK surface.
- No speculative abstractions. Build what the current phase requires.
- No backwards-compatibility shims or feature flags unless explicitly asked.

## Phase discipline
- Do not implement logic from a later phase while working on an earlier one.
- Stub files are fine; partial implementations that mix phase concerns are not.
