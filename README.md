# acp-kit

[![CI](https://github.com/kfet/acp-kit/actions/workflows/ci.yml/badge.svg)](https://github.com/kfet/acp-kit/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/kfet/acp-kit.svg)](https://pkg.go.dev/github.com/kfet/acp-kit)
[![Go Report Card](https://goreportcard.com/badge/github.com/kfet/acp-kit)](https://goreportcard.com/report/github.com/kfet/acp-kit)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

Reusable Go packages for ACP-backed chat relays such as `poe-acp` and `slack-acp`.

Module:

```go
module github.com/kfet/acp-kit
```

Requires Go 1.25+ (uses `os.Root` sandboxing and the `tool` go.mod directive).

## Packages

- `client` — stdio ACP child process client: initialize, sessions, prompts, caps, model selection, auth hooks, fs callbacks. Includes two `SessionUpdateSink` decorators: `ValidatingSink` (hold the visible message until it passes validation) and `TurnLiveness` (bound a turn by agent progress rather than wall-clock).
- `client/auth` — small schema for ACP auth method/result metadata.
- `state` — conversation-key to ACP-session manager: stable cwd allocation, best-effort resume, idle GC, system-prompt fallback regime.
- `attachments` — cwd-local attachment sandbox plus ACP `ResourceLink` / embedded text resource blocks.
- `skills` — load embedded/host fir-style skills and format `<available_skills>` catalogs.
- `interject` — mid-turn quick replies: fork the running session, answer the new message, and let the fork's verdict (none / inform / abort) decide the main turn's fate; with fir's `_fir/session/steer` the exchange is recorded (none) or injected into the running turn (inform), otherwise it is merged into the next main prompt as text.
- `convo` — the shared conversation → ACP-session manager core every relay puts between its chat surface and the agent: sticky per-conversation `!model` overrides (optional persistent `Store`, lazy `ApplyModel`), a turn runner (`Serial` FIFO or `Supersede`), a race-safe in-flight registry (`Active`: `!stop`, turn-token `CancelToken`, claim-when-idle), a sheddable per-session `Queue`, a pluggable turn `Liveness`, a default `command.Controller` with relay `Hooks`, and one `Dispatch` entry (relay filters → broker → passthrough → prompt). Standard `!commands` are on by default. Relays inject a `Sink`, `Before`/`After` filters, relay-only `Extra` commands, `Sessions` (`state.Manager` satisfies it) and hooks.
- `command` — the shared relay chat-command surface: the `!login` family and its two-call interactive-auth bridge (also used by `!mcp login <server>` to authorise OAuth MCP servers from a browser that is not on the agent host), plus `!help` / `!status` / `!model` / `!new` / `!stop` / `!schedules` over a relay-supplied `Controller`. All session controls are implemented once as exported *actions*, so the `!command` a human types and the MCP tool an agent calls run the same code.
- `mcphost` — generic self-hosted MCP server: unix socket, reconnecting redirector subprocess, per-session token auth, MCP JSON-RPC loop. Zero consumer-specific logic. Survives a consumer that re-execs itself in place (stable socket dir, token registry carried through the environment).
- `relaytool` — the **agent→relay loopback**: exposes the relay's own bot interface to the agent as MCP tools (`status`, `list_models`, `set_model`, `new_session`, `post`, `send_file`, `list_attachments`, `fetch_attachment`, `schedule`, `list_schedules`, `unschedule`) over `mcphost` + `command`.
- `schedule` — durable, conversation-scoped scheduled prompts with per-item budgets (deadline, fire count, silent-streak stop), breadth and rate bounds, for relays that can inject a prompt out of band.
- `statusline` — wire contract for the `dev.acp-kit.status-line/v1` ACP extension: mood/plan payload that agents emit on `session/update._meta`, plus provider-emoji and short-model-name derivation, so relays can render a compact `🏛️ opus-4.5 • steady • 2/5` status line.
- `terminal` — agent-side ACP terminal driver: foreground exec with timeout, a bounded pool of background commands, and leak cleanup, over a narrow `Conn` interface.
- `sysprompt` — compose base relay prompt, operator extra text, and skill catalogs.
- `remotefs` — make relay-side paths (session cwd, staged prompt files) exist on the host where the agent actually runs, for relays whose agent is reached over ssh. `Fetch` brings a file the agent produced back the other way. `Local` is the no-op/identity for a local agent.
- `update` — the owner-only `!update` chat command: update fir and/or the relay binary via relay hooks, keep `fir.prev` for `--rollback`, `--check` versions (disk / running / dist.lock), on a fleet-managed host run the configured converge command instead and report its outcome, cancel in-flight turns on `--force`, then ONE graceful reload; a marker file lets the new image report `fir X → Y, relay A → B` into the requesting conversation. Never hard-restarts.
- `autoupdate` — background auto-update for relays: poll, stage + verify (distkit), one owner-approval message edited in place, apply at idle via graceful reload, health gate with automatic rollback to `.prev`, cooldown, quiet hours, fleet dist.lock-drift offers that run converge on approval.
- `paths` — XDG state/config path helpers.
- `log` — opt-in debug logging.

## Adopting the loopback (`relaytool`)

A relay needs four things, in this order:

1. A `mcphost.Host` created **before** the agent starts, with
   `client.Config.MCPServersForSession` returning
   `host.ServerConfigForSession(<conversation key>)`, and
   `mcphost.MaybeRunRedir` intercepted at the top of `main`.
2. `relaytool.New{Broker, ConvToken}`, where `ConvToken` maps the mcphost
   session key to whatever opaque token the relay hands the broker. Pass nil
   when they are the same string.
3. `tools.Register(host)` **after** the `Controller` is wired, because the
   capability-dependent tools are chosen by asking the broker what the
   Controller can do.
4. `tools.EndTurn(convToken)` once per completed turn, after the turn is no
   longer in flight. Without it a deferred `new_session` never applies.

## Sending files to the chat (`send_file`, MCP files extension)

`mcphost` implements the server side of the draft MCP extension
[`io.modelcontextprotocol/files`](https://github.com/modelcontextprotocol/experimental-ext-file-uploads/blob/main/specification/draft/file-uploads.md):

- `server/discover` (protocol `2026-07-28`) and `initialize` advertise
  `capabilities.extensions["io.modelcontextprotocol/files"] = {maxInlineBytes, upload?}`
  (`Config.MaxInlineBytes`; 0 = 8 MiB, negative = extension off).
- A tool whose input schema has a top-level property built with
  `mcphost.FileSchema` (`x-mcp-file`) is listed in `tools/list` only when the
  request's `_meta["io.modelcontextprotocol/clientCapabilities"].extensions`
  declares the extension. Calls are accepted from any client.
- Before the handler runs, every file argument is validated (shape, decoded
  size, `maxSize`, `accept`, `digest`, duplicate ids, inline total); a failure
  is `isError` without running the tool. Handlers get the bytes with
  `mcphost.DecodeFile`.
- Out-of-band transfers use the relay's own https URLs: `Host.SetUploads`
  (an `UploadProvider`) turns data-less file arguments of `Host.ToolCall`
  tools into `upload_required` with an HMAC-signed, single-use
  `requestState`, and a `CallHandler` can return `Result.Downloads`. See
  [docs/files-oob.md](docs/files-oob.md) for the wire shapes and recipes for
  Slack, Zulip and Poe.

`relaytool` builds `send_file` on it. The tool appears when the broker can
deliver files: implement `command.FilePoster`
(`PostFileTo(convID, command.OutFile) ([]string, error)`) on the Controller or
the Poster, or pass one to `Broker.SetFilePoster`. The file goes to the calling
conversation only. `Config.MaxFileBytes` sets the per-file `maxSize`.
Implement `command.UploadTargeter` as well and large files skip the socket:
the client uploads them to the platform and `send_file` posts the stored file.
Implement `command.DownloadLinker` and the agent gets `list_attachments` and
`fetch_attachment`, which hand a user's attachment to the client as an MCP
download. Implement `command.AttachmentSaver` too, and the relay saves the file
for the agent instead; the link, which works without a login, is then the last
resort.

## Surviving a consumer re-exec (`mcphost`)

A relay that hot-reloads by `syscall.Exec`ing its new binary in place tears the
`mcphost.Host` down and builds a fresh one, while the agent's redirector
subprocess — a child of the **agent**, not of the relay — keeps running. Without
the three opt-ins below the agent silently loses every loopback tool for the
rest of its session: the socket path moved, the old socket was unlinked, and the
successor never minted the token the redirector holds.

1. `mcphost.Config.Dir` — pin the socket to a fixed directory (under the relay's
   StateDir), instead of the default fresh `MkdirTemp` one.
2. `host.ExportTokens()` before the exec, `host.SeedTokens(blob)` on the
   successor before `Listen`. The blob rides the relay's existing reload env-var
   contract. It is a bearer credential for every live session: environment only,
   never a file.
3. `host.CloseForExec()` on the reload path (leaves the socket path in place)
   versus `host.Close()` on a genuine shutdown (unlinks, and removes the socket
   directory only if `mcphost` created it).

The redirector rides out the gap by redialling on a 50ms→2s schedule for ~30s
and **replaying `initialize`** on the new connection, because the host's MCP
state is per-connection. A request that was in flight when the connection
dropped is failed back with a JSON-RPC error rather than replayed — a
`tools/call` may already have had its side effect, and a duplicate post is worse
than a retryable error.

All three are additive: a consumer that does not set `Config.Dir` gets exactly
the previous behaviour.

Implement `command.Poster` and/or `command.Scheduler` on the Controller (or
hand them to `Broker.SetPoster` / `SetScheduler`, which `convo.Config` does) to get
`post` and the scheduling tools; implement neither and they are simply not
advertised. `poe-acp` implements neither — it answers one HTTP request per
turn and has nothing to speak on afterwards — and gets the read/steer subset.
`zulip-acp` implements both.

## Contracts worth preserving

- Idle GC drops only in-memory session bindings; it never removes conversation cwds.
- `state` uses three system-prompt regimes, picked from `client.Caps().SystemPromptVia`:
  - the stable ACP capability `agentCapabilities.sessionCapabilities.systemPrompt`: the prompt is sent as `params.systemPrompt` (`{mode: "append", content: [text]}`) on `session/new`, and re-sent on `session/resume`, `session/load`, `session/fork` and respawn recovery;
  - the deprecated acp-kit extension `agentCapabilities._meta["session.systemPrompt"]` (kept for one release): the prompt is sent via `session/new._meta`;
  - neither: it is exposed once through `TakePendingSystemPrompt`, and re-armed after resume.
- `skills.LoadBuiltin` requires an app-specific prefix so different relays do not collide in `$TMPDIR`.
- `attachments.Store` writes through `os.Root`; hostile filenames cannot escape the per-message directory.
- `remotefs` exists because an agent command line is opaque and the ACP handshake never reports the agent's host: remoteness must be operator configuration. A remote agent that receives a nonexistent `cwd` does not fail — it falls back to `$HOME` — so provisioning failures must be surfaced loudly by the caller rather than fallen through.
- `mcphost` binds a tool call's session key **server-side from the connection token**. `relaytool` therefore never accepts a conversation as a tool argument — every loopback tool acts on the conversation the call came from, and only that one. Do not add a `target` parameter without a threat model.
- `mcphost.Listen` refuses to bind over a socket a **live** process is still serving, but freely unlinks a stale one. After a same-PID exec the previous holder was this very process, so removing its socket is correct, not racy.
- `update` never restarts the relay: if `--force` cannot drain the cancelled turns it reports and stops, because a hard restart loses queued messages.
- A loopback tool must never destroy the turn that is calling it. That is why `relaytool` exposes no `stop`, and why `new_session` is deferred to `Tools.EndTurn`.
