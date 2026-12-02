# MCP as a compiled-in protocol client

status: proposed
date: 2026-12-02

## Context

The mission rejects a runtime plugin ecosystem and preserves one native Go
binary with no plugin runtime. Model Context Protocol servers, however, are a
demonstrated workflow: the same operator runs a tool hub (magpie) and a
code-graph service (codegraph) that already speak MCP to other agents.
Adopting MCP by writing a plugin system would violate the mission; refusing
MCP entirely would leave a real workflow unsupported.

## Decision

Implement MCP as a hand-written protocol client in `internal/mcp`
(zero new dependencies) that adapts server tools into the ordinary
`tools.Tool` interface. Servers deliver capabilities as data: tool names,
descriptions, schemas, and results. Nothing downloads code, and the package
imports nothing outside stdio, `logx`, `llm`, and `tools`. The core agent
loop stays unaware of MCP; `cmd/thooh` wires servers into the registry the
same way it wires local tools.

Tool exposure is a first-class decision: lazy by default (`mcp_search`
discovers and registers on demand, because declarations cost tokens every
request), direct for small trusted sets, hidden to park an entry. Tool calls
are never retried; connection steps retry with a fresh dial. Subagents do
not see MCP tools: a child agent opening processes and network sessions by
itself is a capability jump nobody asked for, and inspect children keep their
fixed local registry as the capability boundary.

## Alternatives rejected

- Plugin runtime with runtime-registered providers (rejected: the mission's
  non-goal; version and sandbox surface for no demonstrated need).
- MCP SDK dependency (rejected: one more require line against the
  single-binary constraint; the protocol surface thooh needs is three
  methods over two transports).
- Per-tool exposure overrides and a fourth exposure tier copied from other
  agents (rejected: no demonstrated workflow; three tiers already cover
  hub-style and single-tool usage).
- OAuth flows (deferred, not rejected: no current server needs it; revisit
  when a real server requires it, likely gated the same way).

## Consequences

Searching costs one extra provider round-trip before a new tool is usable.
Discoveries change the declared tool set, which invalidates provider tool
caches; that trade is accepted for lazy servers precisely because they are
large and infrequently used. Rollback is one feature flag: `features.mcp`
defaults to false, and with it off no server is contacted.
