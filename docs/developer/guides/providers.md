# Providers

## The Simple Idea

A provider is the adapter between Thooh and a model API. Thooh speaks its own small internal language; providers translate that into Anthropic, OpenAI, OpenRouter, or Gemini requests.

## The Problem

Different model APIs use different request shapes, response shapes, tool-call formats, auth methods, retry behavior, and token accounting. OpenRouter uses an OpenAI-compatible Chat Completions shape while OpenAI itself uses the newer Responses API in Thooh.

Thooh should not bake any one provider into the agent loop.

## How Thooh Solves It

Thooh defines one provider interface:

```go
type Provider interface {
    Name() string
    Complete(ctx context.Context, req Request) (*Response, error)
}
```

The core loop sends an `llm.Request`. The provider returns an `llm.Response`. Everything provider-specific stays behind the adapter.

## Streaming

`Complete` is blocking by design and always returns a finished response, and the
assembled response stays the only authoritative result. Streaming is the
transport for the adapters that support it (`internal/llm/anthropic/stream.go`,
`internal/llm/openai/stream.go`), and it is also the progress channel: text
deltas go to `req.OnDelta` as they arrive so the UI can show the model working
instead of a spinner.

A delta is display-only. The consumer builds its blocks from the response, not
from the deltas, so a provider that cannot stream simply never calls `OnDelta`
— `chatcompletions`, `google`, and the buffered Codex path do exactly that.

One consequence is that a delta cannot be replayed: a retried attempt restreams
from the beginning, so the consumer has to discard what the failed attempt
painted. That is what `llm.DeltaReset` is for.

Three reasons for the transport:

- Live progress. The reasoning summary is only carried by deltas; it is never
  part of the assembled `Response`, so a non-streaming client cannot show it.
- No fixed client deadline. A `http.Client.Timeout` caps how long one generation
  may take regardless of progress. The streaming clients set no timeout and let
  the caller's context bound the request; every caller has one (Ctrl-C in chat,
  `--timeout` headless).
- The Messages API requires streaming above a `max_tokens` threshold, so raising
  `defaultMaxTokens` will not need another transport change.

A gateway that ignores `stream: true` and answers with one JSON body is still
accepted: the reader tells the two apart from the first line of the body.

Adapters must propagate the error from reading a response body. Discarding it
turns a cancelled request into an apparently successful empty body, which then
surfaces as a decode failure rather than the cancellation that happened.

## Current Providers

| Provider config | Auth | Adapter |
| --- | --- | --- |
| `provider: anthropic` | `ANTHROPIC_API_KEY` | `internal/llm/anthropic` |
| `provider: openai` + `openai_auth: api_key` | `OPENAI_API_KEY` | `internal/llm/openai.Client` |
| `provider: openai` + `openai_auth: subscription` | `thooh login` device-code credentials | `internal/llm/openai.CodexClient` |
| `provider: openrouter` | `OPENROUTER_API_KEY` | `internal/llm/openrouter` |
| `provider: google` | `GOOGLE_API_KEY` | `internal/llm/google` |

When an API-key provider is selected without its key, Thooh names the required
environment variable, links to the provider's key-creation page, shows an
`export` command with a placeholder value, and suggests `thooh doctor` to check
the local setup. This guidance does not apply to OpenAI subscription auth,
which uses `thooh login` instead.

With `openai_base_url` set, `OPENAI_API_KEY` is optional: Thooh omits the
Authorization header when it is unset, so a local unauthenticated gateway needs
no credentials at all. A gateway that does require a key answers 401, and the
error hint names `OPENAI_API_KEY`.

## How Models Are Chosen

The config `model` value is passed through to the provider. If omitted, Thooh chooses a provider-aware default.

In the TUI, `/model` opens a model picker. It changes the active model for the current session and saves that session metadata.

## What To Be Careful About

- Provider adapters should translate, not decide product behavior.
- Retry and response parsing belong in provider packages.
- The core agent loop should not care whether a response came from Anthropic, OpenAI, OpenRouter, or Google.
- Subscription/Codex auth is experimental and should be documented carefully.

## Where To Look

- `internal/llm/provider.go`: provider-neutral types.
- `internal/llm/anthropic`: Anthropic adapter.
- `internal/llm/openai`: OpenAI adapters.
- `internal/llm/chatcompletions`: reusable OpenAI-compatible Chat Completions translation.
- `internal/llm/openrouter`: OpenRouter adapter wiring.
- `internal/llm/google`: Google Gemini adapter.
- `internal/auth`: subscription credential storage and refresh.
- `cmd/thooh/main.go`: provider selection.
