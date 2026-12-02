# MCP

Thooh connects to [Model Context Protocol](https://modelcontextprotocol.io)
servers with a built-in, hand-written client. It is a protocol client, not a
plugin runtime: servers describe their tools as data, thooh registers those
tools as ordinary `tools.Tool` values, and everything else — approvals,
serialization, output caps, transcript invariants — flows through the same
machinery as built-in tools. The core agent loop is unaware of MCP.

The feature is off by default. Enable it with `features.mcp: true` in
`thooh.yaml`.

## Configuring servers

```yaml
features:
  mcp: true
mcp:
  servers:
    hub:
      url: http://127.0.0.1:3425/mcp/magpie/hub/thooh
      description: tool hub for dingtalk docs and more
      timeout_s: 30
    codegraph:
      command: codegraph
      args: [serve, --mcp]
      exposure: direct
```

One entry is either stdio (`command` + `args`, optional `env`) or streamable
HTTP (`url`, optional `headers`). Setting both is rejected. `env` values,
`headers` values, and `args` elements expand `${VAR}` from the thooh process
environment; an unset variable expands to empty, which surfaces as a bad
credential at first use instead of silently sending a literal.

## Exposure: lazy, direct, hidden

Tool declarations cost tokens on every provider request, so when MCP tools
reach the model is a decision, not an accident:

| Exposure | Behavior |
| --- | --- |
| `lazy` (default) | Tools are not declared. The server connects on first use. The model finds them with `mcp_search`; matches are registered, and appear in the declarations of the following requests. |
| `direct` | thooh connects at startup (bounded by 10 s), lists the tools, and declares them all up front. A failed entry warns and is skipped; chat never blocks on a bad server. |
| `hidden` | The entry is kept in config but never connected and no tools exist. |

A chat with only `direct` servers gets no `mcp_search` tool — there is
nothing left to discover. A chat with any `lazy` server registers exactly one
extra tool, `mcp_search`, and a one-line-per-server catalog block in the
system prompt, the same "directory, not content" pattern the skills catalog
uses.

Loaded tools are named `mcp__<server>__<tool>`: characters outside letters,
digits, and underscores become `_`. The name is what approvals match and what
the transcript records, so a tool's origin stays traceable. When two servers
produce the same sanitized name, the first one wins and later collisions are
reported in the search result instead of silently replacing it.

## mcp_search

The discovery tool takes a `query` (a few descriptive words) and an optional
`limit` (default 8). It lists the lazy servers' tools, ranks the results, and
registers the matches:

1. a query equal to a tool's name ranks that tool first;
2. a tool matching more distinct query terms outranks one matching fewer,
   whatever the individual scores — mirroring how pi ranks discovery;
3. among equals, matches in the tool name outrank matches in descriptions;
4. ties keep server listing order, so results are stable.

The search result reports what was loaded with one-line descriptions. If a
server cannot be connected it is reported once and skipped; one dead server
does not fail the search.

## Behavior and boundaries

- Servers connect lazily, on the call after a transport failure. Tool calls
  are never retried — a retried call could run the remote tool twice.
  Connection and listing steps retry transient failures (408/429/5xx,
  network errors) with a fresh dial.
- Every request is bounded by `timeout_s` (default 60 s). A server-reported
  tool error (`isError`) surfaces as an error result that keeps the server's
  text.
- Tool results are capped with the shared head-and-tail truncation at
  `tools.MaxOutputBytes` (64 KiB), the same as `bash`.
- MCP tools are always classified serial: a remote call's side effects are
  unknown, so they fail closed to serial execution like `bash`.
- chat and `thooh run` share the same wiring. Subagents never see MCP tools
  or `mcp_search`: inspect children get a fixed local registry, and a child
  should not open processes or network sessions by itself.
- `stdio` servers close in order: stdin closed, SIGTERM to the process group,
  then SIGKILL after a grace period, so wrappers like `npx` do not leave
  orphan children.
- Not in this version, by decision (see the note below): OAuth and other
  authentication flows beyond static `headers` (`login`-style integration),
  MCP resources, per-tool exposure overrides, and resuming a session with its
  previously loaded tool list — `resume` restarts with a fresh registry and
  the model can search again.

## Security posture

MCP extends what thooh's process can reach: a stdio server is a child
process, an HTTP server is an outbound connection, and every tool call can
carry side effects on the other end. Thooh does not sanitize what servers
return and does not judge commands; the boundary is still the environment
thooh runs in, the same stance as the `bash` tool. Configure only servers
you control or trust, keep credentials in `env`/`headers` with `${VAR}`
references rather than literals where possible, and prefer `lazy` exposure so
a server is contacted only when something actually asks for it.

Decision record: [`.harness/specs/notes/proposed/mcp-client.md`](../../.harness/specs/notes/proposed/mcp-client.md)
