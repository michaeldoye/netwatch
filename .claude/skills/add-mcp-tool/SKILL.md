---
name: add-mcp-tool
description: Add a new MCP tool to the Netwatch server, or change the arguments, output or side effects of an existing one. Use for any change to what the Claude agent can read or do through the server.
argument-hint: "[tool name]"
---

# Add or change an MCP tool

Every tool is attack surface that an AI agent, steered by untrusted network data, can reach. A tool is added deliberately or not at all.

Tool: **$ARGUMENTS**

## 1. Decide whether it should exist

Answer these for the user before writing code, and wait for a yes on anything in the second group.

- What question or action does the agent need that the existing tools cannot serve?
- Is it read-only or acting?

Needs explicit approval and a threat-model update:

- any acting tool
- any tool that takes free text, a URL, a path, a hostname or an address
- any tool that returns data not already exposed
- anything that blocks, deletes, executes or reaches outside the LAN

## 2. Specify it

Write this down in `docs/decisions/`:

- name, one-sentence description as the agent will see it
- each argument: type, validation, range, default
- output shape, row cap, byte cap
- every error message the agent can receive
- side effects, audit record, rate limit
- the worst thing a hostile caller with a valid token can do with it, and why that is acceptable

## 3. Build it test-first

- Arguments are parsed into validated types at the boundary. No raw strings reach the store or a runner.
- Queries live in `internal/store`, with placeholders.
- Acting tools: write the audit row, check the rate limit, then act, all with a context deadline.
- Output is bounded. Untrusted strings are returned as separate data fields.
- Errors to the agent are fixed messages. Internal detail is logged.

Tests, at minimum:

- each argument: valid, each invalid class, boundaries
- output caps hold with more data than the cap
- hostile strings in stored data come back verbatim and change nothing
- acting tools: audit row exists even when the action fails; rate limit holds across restart; context cancellation mid-action
- a fuzz target over the argument parser

## 4. Wire it in, closed by default

- Register the tool in `internal/mcpserver`.
- The agent definition in `docs/BRIEF.md` enables tools by name. Add the tool there: read tools with `always_allow`, acting tools left on approval unless the user decides otherwise.
- Update the tool list in `docs/BRIEF.md` and the threat model.

## 5. Gate and review

Run the `quality-gate` skill, then `review-change`. The `security-auditor` must review every tool change. Its findings at high or above block the commit.

## 6. Report to the user

The new tool's description, its arguments, what it can do at worst, and the exact change needed to the deployed agent definition. A tool the agent definition does not enable is unreachable, so the deployment step is theirs to take.
