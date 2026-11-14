# CLI

## Commands

| Command | Description |
| --- | --- |
| `thooh` | Open interactive chat mode. |
| `thooh chat` | Open interactive chat mode explicitly. |
| `thooh run [options] <prompt>` | Run one headless prompt and exit without session persistence. |
| `thooh agents` | List discovered agent prompts and where each came from. |
| `thooh sessions` | List saved chat sessions. |
| `thooh doctor` | Check local config, credentials, sessions, git, and workspace readiness. |
| `thooh sessions search <query>` | Search saved session transcripts locally. |
| `thooh resume <id>` | Resume a saved chat session. |
| `thooh login` | Log in to an OpenAI ChatGPT/Codex subscription with device-code auth. |
| `thooh logout` | Remove stored OpenAI subscription credentials. |
| `thooh version` | Print the build-time Thooh version. Also available as `thooh -v` and `thooh --version`. |
| `thooh help` | Print usage. |

## Global flags

| Flag | Description |
| --- | --- |
| `--agent <name>` | Replace the built-in system prompt with `<name>.md` from `~/.thooh/agents/` or `.thooh/agents/`. Accepted anywhere in the arguments, before or after a subcommand, and in `--agent=name` or `--agent name` form. |

`--agent` is extracted before subcommand dispatch, so it works with `thooh`,
`thooh chat`, `thooh run`, and `thooh resume`. An unknown name exits non-zero and
lists what exists rather than falling back to the coding prompt. Sessions record
the agent they were started with, so `thooh resume` keeps it unless a different
`--agent` is given.

## Environment

- `ANTHROPIC_API_KEY` is required when `provider: anthropic`.
- `OPENAI_API_KEY` is required when `provider: openai` uses `openai_auth: api_key` against OpenAI itself. It is optional with `openai_base_url`: when unset no Authorization header is sent, so an unauthenticated local gateway works out of the box.
- `OPENROUTER_API_KEY` is required when `provider: openrouter`.
- `GOOGLE_API_KEY` is required when `provider: google`.
- `openai_auth: subscription` uses stored ChatGPT/Codex device-code credentials created by `thooh login` instead of an API key.

## Runtime Notes

- `thooh` with no subcommand defaults to chat.
- `thooh run` executes one prompt without opening the TUI, prints the final answer, and exits. It is intended for scripts and eval harnesses.
- `thooh run` applies a `10m` timeout, does not create or update sessions, and supports `--json` for a machine-readable summary containing elapsed time and tool counts.
- Headless runs receive the standard tool registry and do not use interactive `tool_approvals`. Run Thooh inside a VM or sandbox that provides the required filesystem, process, network, and credential boundaries.
- The removed `--permission` option returns migration guidance instead of being silently accepted.
- `thooh run` accepts prompt text as arguments. Piped stdin is the prompt when no argument is given (`cat prompt.md | thooh run --json`), and is prepended to the arguments when one of them is `-` (`git diff | thooh run "Review this diff" -`). stdin is not read otherwise, so a harness that holds an idle pipe open cannot block the run.
- `thooh doctor` is local-first: it checks config, required credential presence, session store access, git availability, and whether the current directory is a git workspace without calling providers or printing secrets.
- The interactive `@` file picker indexes files under Thooh's effective startup working directory and inserts paths relative to that directory.
- `thooh login` prints the OpenAI Codex device-code URL and one-time code, then stores refreshable subscription credentials in `~/.thooh/auth.json` with file permissions intended to protect secrets.
- `thooh logout` deletes the stored OpenAI subscription credential entry.
- Resuming a session attempts to change into the saved session cwd. If unavailable, Thooh warns and stays in the current directory.
- Session saves happen after each user turn through the TUI `WithAfterSend` callback. When an interactive quit interrupts an active turn, Thooh cancels the turn and waits for this save before exiting. If the save fails, Thooh keeps the TUI open and lets the user retry by quitting again. A second interrupt while cancellation or a retry is pending forces an immediate exit.

## Process Boundary

`cmd/thooh.run(args, streams)` is the command dispatcher. It installs signal
handling, writes through the supplied stdin, stdout, and stderr streams, and
returns the command's exit code. Command helpers return status codes rather
than terminating the process.

The top-level `main` function contains the only `os.Exit` call. Before reaching
that boundary, `execute` initializes logging, defers logging cleanup, and calls
`run`. This guarantees cleanup completes before both successful and failed
commands terminate.
