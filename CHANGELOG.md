# Changelog

All notable changes to acp-kit will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html)
once it leaves v0.

## [Unreleased]

## [0.67.1] - 2027-01-01

### Fixed
- `state`: idle GC no longer closes a session whose turn is still running. A turn longer than `IdleTimeout` (30 minutes) was cut: its tools stopped, and later updates had no sink, so the relay reported the agent as wedged. GC now skips a session whose `Mu` is held, and the idle window starts again after the turn.

## [0.67.0] - 2026-12-28

### Security
- `fetch_attachment` saves the file whenever the relay can (`command.AttachmentSaver`), also for a client with MCP downloads. Before, such a client got a download link, which works without a login. It makes no link for a client that cannot use one.

## [0.66.0] - 2026-12-28

### Added
- `statusline.StateSegment` and the topic state names: the footer segment that says `✅ done`, `👉 needs you`, `⏳ waiting` or `⛔ blocked`. It never says done while work is live.

## [0.65.0] - 2026-12-26

### Added
- `interject.AskInform`: `Ask` for a message that the main session must have, for example one that names files. A verdict that would keep it from the main turn becomes Inform.

## [0.64.0] - 2026-12-26

### Added
- `command.AttachmentSaver`: an optional extension of `DownloadLinker`. For a client without MCP downloads, `fetch_attachment` saves the file on the agent's host and reports the path. A client with MCP downloads still gets a download target, and a saved file only when no link can be made.
- `mcphost.Call.Downloads`: tells a tool whether the client accepts MCP downloads.

## [0.63.0] - 2026-12-24

### Changed
- `client`: `Models` takes the model list from `config_option_update`, so an agent that pushes a changed list needs no request.
- **Breaking:** `convo.ApplyModel` no longer sends session/options at each turn; `convo.OptionsReader` is removed.

## [0.62.0] - 2026-12-24

### Added
- `convo.Config.DefaultModel`: the model of every conversation with no override, an exact id or a selector. The Manager reads it at each turn and never copies it into a conversation, so a new default or a newer model reaches all of them.

### Changed
- A model selector now sticks. A conversation set to `anthropic/claude-opus-*` keeps the selector, and `ApplyModel` resolves it at the start of each turn, so the conversation moves to a newer model by itself. Before, it kept the exact id that the selector gave when it was set. An exact id stays a pin. `ApplyModel` first refreshes the model list with session/options when the agent supports it (new optional `convo.OptionsReader`). When nothing matches, the session keeps its model.
- `!status` shows `follows <selector>`. `SessionStatus.OverrideModel` holds the choice, `EffectiveModel` the exact id.
- **Breaking:** `command.Controller.SetModelOverride` can receive a selector. `convo.Overrides.Get` can return one. `ApplyModel` no longer marks the override as applied in `Overrides`; the Manager records what it pushed.

## [0.61.0] - 2026-12-23

### Added
- `command`: model selectors. `anthropic/claude-opus-*` and `anthropic/opus/latest` name the newest model of a family; versions compare as numbers, and dated ids and variants (`-fast`, `:batch`) do not match. `SelectModelID` resolves one against the agent's model list; `IsSelector` and `LatestModel` are the parts. `!model`, `Broker.SelectModel` and convo's `SetModelOverride` accept a selector and store the exact id. With no match, or before the agent lists its models, they refuse and change nothing.

## [0.60.0] - 2026-12-23

### Changed

- interject: `Reply.Tag` states in plain English what the side branch does to the main turn; new `Reply.Header` label.

## [0.59.0] - 2026-12-22

### Added
- `command`: `!login` accepts a unique case-insensitive prefix of a provider name (`!login anth` → anthropic). An ambiguous prefix lists the matches and starts no login.

## [0.58.0] - 2026-12-15

### Added
- `state`: `Manager.AdoptSession(key, sid)` binds a session made outside the manager (for example a session/fork) to a conversation, so its next `GetOrCreate` resumes it. `Manager.SavedSession(key)` reads the saved id.
- `state`: opt-in resume fallback, `Config.AdoptUnownedSessions` (set it only when each conversation has its own cwd). When a conversation has no saved session id, or the saved id cannot be resumed, and the agent implements the optional `SessionLister` and advertises session/list, the manager adopts the newest session in the conversation's cwd that no other conversation owns (saved or live), and saves it. State from before v0.55.1 keeps its sessions across the upgrade.

## [0.57.0] - 2026-12-15

### Added
- `client`: initial config option values on session setup. `WithConfigValues(ctx, ...ConfigValue)` makes `NewSession`, `NewSessionWithMeta` and `ResumeSession` send them as `configOptions` (ACP session options, stabilized); nothing is sent unless the agent advertises `sessionCapabilities.options`. A repeated id keeps its last value; an empty id is dropped. `ProbeModels` ignores the values.

## [0.56.0] - 2026-12-15

### Added
- `client`: ACP session options. `Caps.SessionOptions` reflects `sessionCapabilities.options`; `AgentProc.SessionOptions(ctx, cwd, sid)` calls `session/options` (returns `ErrOptionsUnsupported` without the capability, and `ErrOptionsSessionUnsupported` for a session id when the agent supports neither load nor resume) and refreshes `Models()` from its model option.

### Changed
- `ProbeModels` asks `session/options` when the agent advertises it, so no throwaway session is created; it falls back to the throwaway session otherwise, or when the answer has no model option.

## [0.55.1] - 2026-12-12

### Fixed

- state: resume restores exactly the session that conversation last used. The Manager now saves each conversation's ACP session id in `<StateDir>/convs/<key>/.session` and on restart resumes that id with `session/resume`. It no longer resumes the newest session that `session/list` returns for the cwd, which could hand one conversation another's session when they share a cwd. With no saved id, or when resume fails, it creates a new session. Keys that are not one safe path component get no saved id.
- state: when two concurrent `GetOrCreate` calls for one key resume the same session, the losing call no longer drops the session the winner holds.

### Changed

- state: `state.Agent` no longer requires `ListSessions`; resume needs only the `session/resume` capability.

## [0.55.0] - 2026-12-11

### Added

- client: `AgentProc.SetTitle(ctx, sid, title)` calls ACP `session/set_title` and returns the title the agent stored. It returns `ErrTitleUnsupported` without sending anything when the agent did not advertise `sessionCapabilities.title` (new `Caps.SessionTitle`).
- client: `AgentProc.SessionTitle(sid)` returns the session title from the latest `session_info_update` (null clears it) or successful `SetTitle`.

## [0.54.2] - 2026-12-07

### Fixed

- state: creating two conversation dirs at once could fail with "mkdirat convs: file exists" (`os.Root.MkdirAll` races on a missing parent). The create now retries.

## [0.54.1] - 2026-12-07

### Fixed

- client: `TurnLiveness.Wrap` (and so `convo`'s turn clock) hid the wrapped sink's `NoticeSink`, so every notice — kit and stable ACP session notices — was dropped during a turn. The wrapper now forwards `OnNotice` when the sink has it.

## [0.54.0] - 2026-12-07

### Changed

- deps: `github.com/coder/acp-go-sdk` v0.13.5 → v0.20.0 (ACP schema 1.32.0). The SDK now models the stable client system prompt, so the request-struct shim (`sysprompt_sdkshim.go`) is gone and the kit sends the SDK's own `NewSessionRequest`, `LoadSessionRequest`, `ResumeSessionRequest` and `UnstableForkSessionRequest`. `session/fork` now leaves out an empty `mcpServers` (optional in the schema).
- client: a `Config.ClientMeta` value that does not encode as JSON now fails initialize with an error naming `client _meta` (the SDK's `_meta` is raw JSON now).
- client: `ReadOnlyPermissions` also checks the tool call's stable `name` (ACP tool-call names, stabilized 2026-09-17), not just its title.

### Added

- client: authentication status (ACP `auth/status`, stabilized 2026-12-07). `Caps.AuthStatus`, `SupportsAuthStatus`, `AuthStatus(ctx)`, `LastAuthStatus`, `Config.OnAuthStatus`; `auth/status_update` notifications are recorded and passed to the callback. Types `AuthStatus`, `AuthState`, `AuthAccount`, `ErrAuthStatusUnsupported`.
- client: the standard `logout` method: `Caps.Logout`, `Logout(ctx)`, `ErrLogoutUnsupported`.
- client: stable session notices (stabilized 2026-10-09). The kit advertises `clientCapabilities.session.notices` and hands each `notice` session update to the session's `NoticeSink` (Kind `NoticeKindSession`, Level = severity, Text = title — description). They never reach `OnUpdate`, so relays that already implement `NoticeSink` show them with no change. A sink without `NoticeSink` drops them.
- command: optional `AuthStatuser` (implemented by `*client.AgentProc`). `Broker.LoginNeeded(ctx)` tells a relay before it creates a session that the user must sign in, with the `OfferLogin` text; `!status` shows a "signed in" line.

### Not adopted (ACP updates reviewed 2026-12-07)

- ACP v2 (Preview): the SDK and every agent the relays drive speak v1; revisit when v2 is stable and the SDK ships it.
- Subagent sessions, plan operations, session compaction: opt-in v1 capabilities. Relays render only the parent session and legacy `plan` checklists; without the opt-in agents keep sending what relays already render. See BACKLOG.
- Terminal authentication: a chat relay has no terminal to run the agent's login UI in; relays keep the `_meta.auth` interactive login.
- Elicitation, boolean config options and the `speed` category: need chat UI (forms, toggles) the relays do not have yet. Not advertised. See BACKLOG.
- `$/cancel_request`: handled by the SDK connection; `session/cancel` stays the kit's turn-cancel path.
- `session/delete`, `additionalDirectories`: no relay flow deletes agent sessions or needs extra roots.
- Already supported before this release: client system prompts, `session/close`, `usage_update`, model config category, `messageId` (passes through to sinks).

## [0.53.0] - 2026-12-01

### Changed

- command: the background login wait runs only when the agent announces `agentCapabilities._meta.auth.wait` (`AuthWaiter.SupportsAuthWait`), so other agents no longer get a false result or a second login.
- command: the agent, not the relay, decides whether a message during a login is a paste. With `_meta.auth.classify` (`AuthClassifier`, `client.ClassifyAuth`) every non-command message goes to the agent as a paste; `not_a_paste` or an unknown state forwards it as chat with a hint, `unknown_login` drops the login and forwards it. Without the capability every message is the paste. `looksLikeAuthPaste` is removed.

### Added

- client: `Caps.AuthWait`, `Caps.AuthClassify`, `SupportsAuthWait`, `SupportsAuthClassify`, `ClassifyAuth`.

## [0.52.4] - 2026-12-01

### Fixed

- command: a login that finishes out of band (device code, a browser on the agent host) no longer swallows the user's next message as a paste. With a Poster and an agent that supports `_meta.auth.wait` (new `client.AgentProc.WaitAuth`, optional `command.AuthWaiter`), the broker waits in the background, drops the pending login and posts "Signed in to <method>." or the error. An agent without wait support is detected and the stray login it starts is cancelled.
- command: a message that does not look like a code or URL during a pending login is forwarded to the agent with a reminder that the login is still waiting (or, without a Poster, kept back with a note) — never taken as a paste.

## [0.52.3] - 2026-11-24

### Changed

- command: when fir sends per-provider login instructions, the relay leads with a neutral "Open this URL to sign in:" plus those instructions; the "paste the URL of the page you land on" text is now only the fallback. Paste prompts say "the code or redirect URL".

## [0.52.2] - 2026-11-20

### Changed

- interject: the fork may now do quick, safe actions itself (open a branch topic, post, react, a short read-only command) instead of "Do NOT call any tools", which nothing enforced. It must not say "now" for work it leaves to the main task, and it reports its own actions in the NOTE so the main task does not repeat them.

### Fixed

- interject: `Parse` accepts a verdict line wrapped in `**` or backticks.

## [0.52.1] - 2026-11-19

### Fixed

- autoupdate: a `>=X.Y.Z` dist.lock entry is a floor. A host at or above it gets no update offer.

## [0.52.0] - 2026-11-19

- `schedule` (breaking): the agent judges when a wait is done. The silent-streak stop is off unless `Config.SilentLimit` > 0; backoff is capped by `Config.MaxBackoff` (0 = 6h, negative = none). `SilentLimit` and `MaxBackoff` constants and `SilentNotice` are gone. When the store stops an item (silent streak, fires, deadline) it fires one more turn whose `Item.Stop` is set and `Text` is `InformText`; that turn may arm a repeat with a fresh budget. `Config.MaxRearms` caps such re-arms per chain (0 = no cap, negative = never inform); `Item.Rearms` is persisted. A scheduled turn may now re-budget its own item via `Retime`, and re-timing resets its silent streak; a human re-time resets `Rearms`. A spent-fires stop is reported when its last fire ends.
- `relaytool`: shorter `schedule` / `unschedule` guidance: unschedule when done; pass id to change timing or budget.

## [0.51.0] - 2026-11-17

### Changed
- `schedule` (breaking): the `MaxDepth` chain rule is gone. Every item has a budget — `Until` (default 24h, at most 7 days) and `MaxFires` (default 20) — and is removed when either is spent. `Fire` now returns a `Result`; each silent fire doubles the next interval (cap 6h), a non-silent one resets it, and 3 silent fires in a row remove the item and call the new `Config.Stopped` (`SilentNotice` is the line to post). A scheduled turn may re-time its own item (new `Store.Retime`) or add a one-shot that inherits the parent's remaining budget (each such child spends one of the parent's fires); it cannot start a repeat or extend a budget. `Add` takes a `Budget`. Version-1 `schedules.json` files are migrated on `Open` and rewritten as version 2.
- `command.Scheduler` gains `Retime`, and `Schedule` takes a `schedule.Budget`; `Broker.Retime` added. `RenderSchedules` shows fires left, deadline and silent streak.
- `relaytool` `schedule` tool: new `until`, `max_fires` and `id` (re-time) parameters; `text` is no longer required when re-timing. The description now says to use one repeating schedule with an exit condition instead of chaining one-shots.

## [0.50.0] - 2026-11-12

### Added
- `interject.Config.Logf`: a refused `_fir/session/steer` call is now logged with its mode, session and error. Before, the error was dropped and the relay fell back to cancel-and-reprompt with no trace.
- `interject` e2e test against a real fir binary (`FIR_BIN`, build tag `e2e`): a main turn longer than fir's idle TTL must take a steer (inform) or a record (none) without a cancel.

## [0.49.0] - 2026-11-12

### Changed
- `interject` (breaking): three actions — `None`, `Inform`, `Abort` (`Queue`/`Steer` and `Queued` removed). The fork may add a `NOTE:` line before the `ACTION CONF` verdict (`Reply.Note`). When the agent advertises `dev.fir.steer/v1`, `Ask` delivers natively via `_fir/session/steer`: None/Abort as a `record` side_query entry the LLM never sees, Inform as a mid-turn `steer` with the Q&A and note; `Reply.Delivered` reports it. Otherwise (or when no turn is running) the exchange stays in the `Take` digest and an undelivered Inform is the relay's to handle (cancel + re-prompt). `Agent` now also needs `Caps` and `ExtMethod`.

## [0.48.0] - 2026-11-11

### Added
- `interject`: mid-turn quick replies. `Interjector.Ask` forks the running main session, asks the new message with a two-number verdict line (`ACTION CONF`: none/queue/steer/abort), closes the fork and keeps the side Q&A; `Take` returns the digest plus queued messages as a prefix for the next main prompt. Opt-in via `Config{Enabled, MinConf}`.

## [0.47.0] - 2026-11-11

### Added
- `client`: `Caps.CloseSession` (from `sessionCapabilities.close`) and `AgentProc.CloseSession`, which sends `session/close` when advertised and falls back to fir's `session/release`.

### Fixed
- `state`: idle GC now closes each stale session on the agent (best-effort, 5s timeout) before dropping it, so the agent frees per-session extension/MCP processes instead of holding them until its own TTL.

## [0.46.0] - 2026-11-11

### Fixed
- `mcphost`: a real client's files-extension declaration was never seen. The request `_meta` was decoded as a map of capability objects, so the string `protocolVersion` and object `clientInfo` the go-sdk sends beside `clientCapabilities` failed the whole decode: x-mcp-file tools stayed hidden and downloads were withheld from fir. `_meta` is now decoded key by key.
- `mcphost`: `initialize` echoes the requested protocol version when it is one the Host speaks (2025-11-25, 2025-06-18, 2025-03-26, 2024-11-05) instead of always answering 2025-06-18.

### Added
- `interop`: test-only package driving mcphost and every relaytool tool with the real `modelcontextprotocol/go-sdk` client (fir's pinned v1.8.0) through a real redirector subprocess: no-silent-fallback guard, negotiation on every SDK protocol version, tools/list + tools/call for each tool (fails if a new tool has no case), errors, upload_required retry, downloads, host restart, golden wire transcripts (`go test ./interop -update`) and draft-spec shape checks.

## [0.45.0] - 2026-11-11

### Added
- `mcphost`: out-of-band transfers for the files extension. `Host.SetUploads(UploadProvider)` advertises `upload`; a data-less file argument of a tool registered with the new `Host.ToolCall` gets `resultType: "upload_required"` with relay-minted https targets (`UploadTarget`: url, PUT/POST, headers, multipart `form`, `expiresAt`, `credentials: "omit"`) and an HMAC-signed `requestState` binding tool, session, canonical arguments, file ids/refs and expiry. The retry is verified (single use, carried across re-exec by `ExportTokens`/`SeedTokens`), `FinishUpload` confirms each file's size and type, and the handler gets `Call.Files`. Credential headers (`Authorization`, `Cookie`, ...) and non-https targets are refused.
- `mcphost`: `CallHandler`/`Result.Downloads` — tools return `_meta` download targets (absolute https URLs), sent only to clients that declare `download`.
- `command.UploadTargeter`, `command.DownloadLinker`, `command.InboundAttachment`, `Broker.SetUploadTargeter`, `Broker.SetDownloadLinker`, `Broker.UploadTargeter`, `Broker.DownloadLinker`, `Broker.PostUploaded`: optional relay capabilities; no change for relays without them.
- `relaytool`: `send_file` accepts out-of-band uploads when the broker has an `UploadTargeter`; new `list_attachments` / `fetch_attachment` tools when it has a `DownloadLinker`. `Tool.Call` carries the full handler; `Register` uses `Host.ToolCall` and installs the upload provider.
- `docs/files-oob.md`: wire shapes and per-platform recipes (Slack, Zulip, Poe).

### Changed
- `mcphost`: `server/discover` now answers in the SEP-2575 shape (`supportedVersions: ["2026-07-28"]`, capabilities, serverInfo in `_meta`), so clients such as fir ≥ v1.52.0 negotiate the revision the files extension requires. Previously the initialize-shaped answer made them fall back to `initialize` on 2025 revisions, where they do not use the extension at all.

## [0.44.0] - 2026-11-11

### Added
- `mcphost`: server side of the draft MCP extension `io.modelcontextprotocol/files`, inline transfers only. `initialize` and the new `server/discover` method advertise `{maxInlineBytes}` under `capabilities.extensions` (`Config.MaxInlineBytes`, default 8 MiB, negative turns it off). Tools with a top-level `x-mcp-file` argument (`mcphost.FileSchema`) are listed only to clients that declare the extension in request `_meta`. File arguments are validated before the handler runs (shape, size, `maxSize`, `accept`, `digest`, duplicate ids, inline total), and handlers decode them with `mcphost.DecodeFile`. No out-of-band upload and no download targets: on stdio the spec requires `https` targets.
- `command.FilePoster`, `command.OutFile`, `Broker.SetFilePoster`, `Broker.CanPostFile`, `Broker.PostFile` and `command.SafeFileName`: an optional capability to deliver a file into the calling conversation as an attachment. `PostFile` reduces the name to a safe base name (control, format and bidi characters removed) and re-serialises the media type, falling back to `application/octet-stream`.
- `relaytool`: `send_file` tool (`file` is an `x-mcp-file` argument, plus an optional `caption`). It is registered when the broker has a `FilePoster`. `Config.MaxFileBytes` sets the per-file limit (default 8 MiB).

## [0.43.0] - 2026-11-07

### Added
- `schedule.Store.Rekey(from, to)`: moves every item armed for one conversation token to another, and persists the move. Fires that run in the old conversation move too, so the depth guard still applies after the move. A relay whose token can change (zulip-acp: a topic rename) calls it, or the items fire into a conversation that is gone and are dropped.
- `relaytool.Tools.Rekey(from, to)`: moves a deferred `new_session` to the new token, so a turn that calls `new_session` and renames its topic still gets the fresh session.
- `command.Broker.Rekey(from, to)`: moves a pending login to the new token. When the new token already has a pending login, that one stays and the old one is cancelled.

## [0.42.0] - 2026-11-07

### Added
- `client`: the stable ACP client-provided system prompt (ACP v1, stabilized 2026-11-06). An agent advertising `agentCapabilities.sessionCapabilities.systemPrompt` gets the prompt as `params.systemPrompt = {mode: "append", content: [...]}` on `session/new`, and the same object again on `session/resume`, `session/load`, `session/fork` and respawn recovery. It is never sent to an agent without the capability, nor with empty content. The SDK (acp-go-sdk v0.13.5) has no type for it; a shim in `client/sysprompt_sdkshim.go` covers it until it does.
- `client.Caps.SystemPromptVia` (`SystemPromptStable`, `SystemPromptLegacyMeta`, `SystemPromptNone`) says which path the agent takes, and `Caps.SystemPromptOverride` reports `systemPrompt.mode.override`. `Caps.SystemPrompt` stays true for either path.
- `client.AgentProc.ResumeSessionWithSystemPrompt`, and `state.SystemPromptResumer`: `state.Manager` resumes through it when the agent implements it, so the prompt is re-sent on resume.

### Deprecated
- The acp-kit `_meta["session.systemPrompt"]` system-prompt extension (`SystemPromptLegacyMeta`). It still works for agents that only advertise the old key, and the client still offers it at initialize. It will be removed in the next release.

## [0.41.0] - 2026-11-05

### Added
- `convo`: `In.Sender` and `Hooks.SessionKey(conv, sender)`. A relay with one session per user (zulip-acp `session_scope: "thread_user"`) sets both, and `!status`, `!stop` and `!mcp login` then use the sender's own session and turn. Unset, nothing changes: one session per conversation. The context-free Controller methods (`StatusFor`, `RelayInfo`, `ACPSessionID`, `StopTurn`, as relaytool and a relay's own panel call them) know no sender and still use the conversation's key.
- `command.ContextStatusReporter` (`StatusForContext`, `RelayInfoContext`), `command.ContextSessionLocator` (`ACPSessionIDContext`) and `command.ContextTurnStopper` (`StopTurnContext`): optional Controller refinements. They get the command's context. The broker prefers them when present. `Broker.StatusContext` is `Status` with a context. The `convo` Controller implements all three.

### Fixed
- `convo`: with per-user sessions, `!mcp login` no longer says "send a message first" while the sender has a live session, `!status` shows the sender's session, model, stats and running turn instead of none, and `!stop` stops the sender's turn instead of nothing. The lookups used the bare conversation id.
- `update`: a converge job's rc file is renamed into place, so the watcher can no longer read it empty and report "Converge failed (exit )" for a job that succeeded.

## [0.40.0] - 2026-11-04

### Added
- `command`: `!mcp login <server>` is handled by the broker instead of passed through to `/mcp login`. It drives the interactive `authenticate` protocol with methodId `mcp:<server>` and `_meta.auth.sessionId`, so a user whose browser is not on the agent host can paste the landing URL back. `!mcp login cancel` and `!login cancel` abort. Other `!mcp` subcommands stay passthrough. A pending MCP login is dropped when its session is reset. An agent that does not know `mcp:*` methods (unknown auth method / method not found) gets the old passthrough.
- `command.SessionAuthenticator` and `command.SessionLocator`: optional capabilities that enable `!mcp login`. `*client.AgentProc` and the `convo` Controller implement them.
- `client.AgentProc.AuthenticateSession`: authenticate within an ACP session. `client.IsUnknownAuthMethod` spots an agent that refused the method id.

## [0.39.0] - 2026-11-03

### Added
- `state.WriteMeta` / `state.ReadMetas`: opaque per-conversation metadata file (`convs/<key>/.conv.json`), so a relay can rebuild its index from the conversation dirs.

### Fixed
- Tests pass on macOS: resolve the `/var` temp symlink, keep unix socket paths short, do not need `/proc`.
- `remotefs` Push: do not quote the local tar's "Write error" (bsdtar on a closed pipe) next to the ssh failure.

## [0.38.0] - 2026-10-29

### Added

- `origin`: new package defining the `dev.acp-kit.origin/v1` `_meta` entry (platform, team, user, channel, thread, message, DM and mention flags) with encode/decode helpers and a context carrier (`origin.With`).
- `client`: an origin carried by the call's context is sent in `_meta` on session/new, session/resume, session/fork and every session/prompt, and re-sent on resume/load after an agent respawn.

## [0.37.3] - 2026-10-29

### Fixed

- `convo`: in `Supersede` mode a new turn now runs only after the turn it displaced has unwound. Before, it ran at once, so the agent got the new prompt while it was still unwinding the cancelled one and answered it with an empty turn. A turn that is superseded while it waits never runs.

## [0.37.2] - 2026-10-29

### Fixed

- `client`: when its context is cancelled, `Prompt` / `PromptTurn` now waits (bounded by 5s) for the agent to answer the cancelled `session/prompt` after it sends `session/cancel`. Before, it returned at once, so the caller's next prompt reached an agent that was still unwinding the cancelled run. An agent that dies in that wait still fails the turn with `ErrAgentDied`.

## [0.37.1] - 2026-10-25

### Fixed

- `MatchModels` (`!model <filter>`, `list_models`) now returns every model whose id or name holds the filter. Before, only the top fuzzy tier was returned, so "sakana" named one model of many.

## [0.37.0] - 2026-10-25

### Added

- `client.AgentProc.ExtMethod`: send an agent extension request (for example fir's `_fir/mcp/tools/call`) for a session. It sets `sessionId` to the wire id, so the call survives a respawn.

## [0.36.0] - 2026-10-23

### Added

- `command.SkillBundle`: a built-in `relay-commands` skill, generated at runtime from the broker command table and the passthrough allowlist, telling the agent which `!` command to give the user (e.g. `!mcp login slack`, and that `!login` is provider OAuth, not MCP auth). Load it with `skills.LoadBuiltinIn` under its own app prefix.
- `command.BrokerCommands` and `command.PassthroughCommands` expose the command tables; `!help` now renders from the same table.

## [0.35.0] - 2026-10-20

### Added

- `command.IDPoster` and `Broker.PostIDs`: a relay can return the ids of the messages a post made. The `post` tool reports them, so an agent can act on its own message (for example, add reactions).

### Fixed

- `statusline` tests cover the `bifrost` and `bedrock` emoji.

## [0.34.0] - 2026-10-09

### Fixed

- `statusline.ShortModelName` takes the model from the last `/` segment, so gateway routes (`bifrost/bedrock/global.claude-opus-5-5`) show `opus-5.5`. It strips Bedrock region and vendor prefixes and the `-vN:M` tail.

### Added

- Provider emoji for `bifrost` (🌈) and `bedrock` (🪨).

## [0.33.0] - 2026-10-06

### Added

- `client.AgentProc.PromptTurn` (and the `client.TurnPrompter` interface) returns a `client.TurnResult` with the stop reason and the turn leaf id from the prompt response `_meta.leafId`. `AbstainResult.LeafID` and `RefuseResult.LeafID` carry it too. `Prompt` does not change.

## [0.32.0] - 2026-10-06

### Added

- `client.AgentProc.ForkSession(ctx, cwd, parent, at, sink)` — calls `session/fork` when the agent advertises `sessionCapabilities.fork` (`Caps().ForkSession`); a non-empty `at` is sent as `_meta.at` (needs `Caps().ForkAt`). The child is registered like `NewSession`/`ResumeSession` and recovered by resume after respawn. Returns `ErrForkUnsupported` so callers can fall back to a fresh session.

## [0.31.0] - 2026-10-04

### Added

- `autoupdate` — relay auto-update. Modes `off | notify | stage (default) | auto`. Polls every ~6h with jitter via distkit's quota-free `/releases/latest` redirect; stages + sha256-verifies next to the binary; posts ONE offer message through a relay `Surface` (edited in place; up to 3 changelog lines, breaking first) and takes owner decisions (`ApplyNow`, `Tomorrow`, `SkipVersion`). Applies at the next idle point outside optional quiet hours via the graceful reload, keeping `<bin>.prev`. The new image must pass `HealthProbe` within 2 min or it restores `.prev`, blocks the version, reloads, and the old image reports why; automatic applies then halt until an owner acts. Max one automatic apply per 24h; `auto` is refused on fleet hosts. A newer release supersedes a pending offer. A release whose notes say `requires fir >= X` updates fir with the relay as one unit. On a fleet host the trigger is dist.lock drift and approval runs the `update` converge path. One reminder after 72h. `Status()` is for `!update --check`.

## [0.30.0] - 2026-10-01

### Fixed

- `update`: the relay no longer crashes when the agent's own updater deletes its directory (Homebrew removes the old `Cellar/<ver>/`). A failed `.prev` promotion is now a warning; the update and reload continue.
- `convo`: a login that ends between `HasPending` and `Handle` no longer crashes the relay; the message is forwarded as a normal prompt.
- No `panic` remains in production code. All `*_must.go` helpers are removed; every former panic (pipes, chmod, OpenRoot, close, marshal, temp dir) returns an error. `.covignore` no longer hides them.
- `client`: de-flaked `TestTurnLiveness_TightRaceKeepsTurnAlive`.

## [0.29.0] - 2026-10-01

### Added

- `update`: `!upgrade` is an exact alias of `!update`.
- `update`: `!restart [--force]` — owner-only graceful reload with no binary change; same lock, marker and Resume report ("Restarted"). Allowed on fleet-managed hosts (plain reload, no converge).

## [0.28.0] - 2026-09-29

### Added

- `command`: `ResolveModel` fuzzily resolves a model query (`anth/opus55` → `anthropic/claude-opus-5-5`): split on `/` into provider and model, letter runs match as ordered subsequences, digit runs by prefix of a whole run, date stamps are ignored; results are ranked by tier, span, then id length. `MatchModels` uses it, falling back to substring.
- `!model <query>` switches when the query resolves to exactly one best candidate, echoing the full id; ambiguous queries list the candidates.
- `!m` alias for `!model`.

## [0.27.0] - 2026-09-28

### Fixed

- `convo`: `Manager.EffectiveModel` and `!status` name the model of the conversation's live session when there is no override, through the new optional `ModelReporter` agent capability (`*client.AgentProc` has it via `CurrentModel`). They used `Models()`' process-wide current, the model of whichever session was opened last.

## [0.26.0] - 2026-09-28

### Added

- `client`: `AgentProc.CurrentModel(sid)` — the model a given session is running, tracked per session from session/new, session/resume, respawn re-establishment, agent config-option updates and successful `SetModel` calls; forgotten on `DropSession`. `Models()` still returns the list and the process-wide current (the model of whichever session was opened last), unchanged.

## [0.25.0] - 2026-09-27

### Added

- `client`: agent supervision, on by default. When the agent child exits unexpectedly the exit is logged (exit code or signal, uptime, and the last 50 lines of its stderr) and the agent is re-spawned with capped exponential backoff (`RespawnMin`/`RespawnMax`, default 1s..60s, reset after `RespawnHealthy`, default 60s), re-running initialize. Sessions the relay holds recover on their next use via `session/resume`, else `session/load` (its history replay muted), else a fresh `session/new` whose id is mapped back to the relay's. Calls made while the child is being replaced wait for it (bounded by their ctx). `Config.NoRespawn` keeps the old one-shot behaviour; `Config.Logger` receives the events; `AgentProc.Restarts` counts respawns.
- `client`: `ErrAgentDied` — calls in flight when the child dies fail fast with it, wrapping the exit result, instead of hanging or surfacing `write |1: file already closed`. A child whose stdio breaks but which does not exit is killed so supervision can replace it.

### Changed

- `client`: with supervision on, `Done` closes only when the AgentProc is finished for good (`Close`, or the `Start` context ending), not on an unexpected exit.
- `client`: child `cmd.WaitDelay` is set, so a grandchild holding the agent's stderr can no longer stall exit detection.

## [0.24.0] - 2026-09-24

### Added

- `convo`: the shared conversation core — model overrides with an optional persistent store, a serial or supersede turn runner, a race-safe in-flight turn registry (stop, turn-token cancel, claim-when-idle), a sheddable per-session queue, pluggable turn liveness, a default `command.Controller` and one `Dispatch` entry with relay filters, commands and hooks. Standard `!commands` are on by default.
- `state`: `Manager.Reset` drops a conversation's session; the next turn starts a new one instead of resuming it.
- `command`: `Broker.SetPoster` / `SetScheduler` supply the optional capabilities apart from the Controller.

## [0.23.2] - 2026-09-23

### Fixed

- `update`: a fleet host refuses `!update` when the relay supplies no `Request.Post`, instead of starting a job whose report would crash the relay.

## [0.23.1] - 2026-09-23

### Fixed

- `update`: the converge job now holds the update lock until it ends (v0.23.0 released it at once, so a second `!update` could start a second job), and the re-exec'd image takes the lock again while it watches the job.
- `update`: the converge report is never lost across the reload (the marker is removed after the post, not before), and an image that shuts down while it watches leaves the marker for the next image instead of reporting a false failure.
- `update`: a stale converge marker is discarded like any other stale marker.

### Added

- `update.Config.SecretEnvNames`: variables dropped from the converge job's environment.

## [0.23.0] - 2026-09-23

### Changed

- `update`: on a fleet-managed host, `!update` (any target) now runs `Config.ConvergeCmd`
  as a detached job instead of refusing. The job's summary (old → new versions, the
  `dist.lock` change, or "already up to date" with the version table) is posted through
  `Request.Post`, or by `Resume` in the re-exec'd image when the job reloaded the relay.
  `--force` now only cancels in-flight turns; it no longer bypasses the lock. A fleet host
  refuses `--rollback`, and refuses `!update` when no converge command is set.

## [0.22.0] - 2026-09-22

### Added

- `update` package: the shared owner-only `!update [fir|relay] [--check|--force|--rollback]`
  chat command. Relays supply `UpdateAgent`/`UpdateSelf` hooks plus `CancelAll`/`WaitIdle`
  for `--force`; the command keeps `fir.prev`, refuses fleet-managed hosts without
  `--force`, serialises via a lock file, and reports across the graceful reload with a
  marker file consumed by `Updater.Resume`.
- `command.Broker.AddHelp` for relay-supplied `!help` bullets.

## [0.21.1] - 2026-09-22

### Fixed

- `client.AgentProc` no longer records session stats for a session with no
  sink, and no longer takes its lock for updates that carry no stats.

## [0.21.0] - 2026-09-22

### Added

- `client.AgentProc.AgentInfo()` returns the agent's name, title and version
  from the initialize response (`agentInfo`).
- `client.AgentProc.SessionStats(sid)` returns what the agent reported about a
  session: its `thought_level` config value (from session/new, session/resume
  and `config_option_update`) and its latest `usage_update` (context tokens,
  window size, cost).
- `state.Manager.Live(key)` reports a key's live session id and last-use time
  without creating a session.
- `!status` shows the agent name and version, context usage, cost and last
  activity when the relay supplies them (`RelayInfo.AgentName`/`AgentVersion`,
  `SessionStatus.ContextUsed`/`ContextSize`/`Cost`/`LastActivity`).

### Changed

- `!status` labels the agent command `agent cmd:`; `agent:` is now the agent's
  name and version.

## [0.20.0] - 2026-09-20

### Added

- `sysprompt.LivenessNote(window)` renders the turn-watchdog disclosure for the
  agent's system prompt from the live window, so an agent knows the no-progress
  window exists *before* it picks a poll interval instead of learning it from
  the death notice. A window `<=0` renders the same default the client falls
  back to.
- `client.DefaultNoProgressTimeout` is now exported, so the note and any other
  caller render the real fallback rather than a copy of it.

## [0.19.1] - 2026-09-18

### Changed

- The `schedule` loopback tool now tells the agent *when* to reach for it. An
  agent turn ends when the agent stops writing, and nothing wakes it again by
  itself; an intention stated in prose ("I will check on that build") therefore
  never runs. The description now instructs the agent to schedule the wake-up
  in the same turn it forms the intention — returning to a task, checking a
  subagent, a build, or any job it started — and to say what to verify in the
  prompt text, so the future turn can act without guessing.

## [0.19.0] - 2026-09-17

### Added

- `client.NoticeMethod` (`_dev.acp-kit/notice`), `client.Notice` and the
  optional `client.NoticeSink` interface give agents a way to report
  operational events — a provider rate-limit retry, a failed compaction —
  out of band. They previously had only one channel: agent message text,
  which is the same ordered stream as the model's answer tokens and
  byte-identical to them. A notice emitted from a background goroutine
  therefore landed wherever the stream happened to be, in practice
  mid-sentence inside the user's reply. No separator or formatting can fix
  that; two independent writers sharing one stream is the bug. A distinct
  JSON-RPC method is the tiebreaker, and a relay can route notices to a
  status line while the answer stream stays the answer.

  The same leak quietly defeated ambient-silence detection, which
  accumulates agent message text to decide whether a turn abstained: an
  MCP server connecting mid-turn counted as a reply.

  A sink that does not implement `NoticeSink` never sees notices and they
  are dropped — correct, since a notice is never part of the answer.
  Malformed, unroutable and failing notices are likewise dropped rather
  than errored: a notice is decoration on a turn, never worth failing one
  over.

- `Caps.Notices` / `AgentProc.AgentSupportsNotices()` report whether the
  agent advertised the extension in `agentCapabilities._meta`. Receiving
  notices does not depend on it — dispatch routes them regardless — but a
  relay can use it to tell "this agent will tell me about provider
  retries" from "this agent will simply go quiet".

### Changed

- `dispatch` now ignores any unrecognized `_`-prefixed method instead of
  answering `MethodNotFound`, per the ACP extensibility spec's
  SHOULD-ignore-unrecognized-notifications rule. This is what makes
  relay/agent version skew safe in both directions. Unknown *core*
  methods still error.

## [0.18.0] - 2026-09-17

### Added

- `probe.Models(ctx, probe.Config{...})` retries `AgentProc.ProbeModels`
  with exponential backoff inside an overall budget. The startup probe
  races agent readiness — `fir --mode acp --wait-mcp` blocks until every
  MCP server is up — and a one-shot probe treats a slow-but-healthy
  agent as a permanently broken one, leaving `Models()` empty until the
  first real conversation session fills it. It is best-effort by
  contract: exhausting the budget is logged and tolerated, never fatal,
  because the model list drives only cosmetic surfaces and a relay that
  will not serve messages until its menu is ready is a worse bug.
  Lifted from slack-acp's `internal/probe`, which has run this policy in
  production; it moves here because all three relays need the same thing
  at the same moment (immediately after `client.Start`). slack-acp and
  poe-acp still carry their own copies and collapse onto this one in a
  follow-up.

- `probe.Tracker` / `probe.Status` record whether the probe has finished
  and whether it succeeded. `Models()` returning an empty list answers
  two different questions with one value — nobody has asked the agent
  yet, or the agent was asked and genuinely has no models — and only the
  second is the user's to fix by authenticating a provider. A relay that
  renders the empty list needs to tell them apart to word it honestly.
  The zero `Tracker` is `StatusPending`, and a run records its outcome
  on every exit path, so a finished probe can never be left reporting
  "still starting".

## [0.17.1] - 2026-09-17

### Added

- `command.MatchModels(all, filter)` is exported: the one matcher behind
  a `!model <filter>` listing — case-insensitive substring on the model
  ID, in the agent's reported order, empty filter matching everything.
  `Broker.ModelList` now calls it rather than inlining the rule. A relay
  that renders the same selection onto its own surface (zulip-acp
  narrows a votable model poll with it) must not re-implement the rule,
  or its widget and this listing's prose would disagree about what
  "opus" matches.

## [0.17.0] - 2026-09-09

### Added

- `client.TurnLiveness.Progress` is exported. `Wrap` is a per-TURN sink
  decorator, which a relay whose ACP `SessionUpdateSink` is
  session-lifetime has nowhere to install — poe-acp enqueues every
  `session/update` onto one drain goroutine and attaches the per-turn
  sink in-band. The kit already exported `IsProgress` so consumers could
  classify updates themselves; it now exports the thing that rule is
  meant to feed, so such a relay can use the watcher without making its
  session sink mutable. `Wrap` calls the same method, so there is still
  one implementation.

- `client.TurnLivenessConfig.NoProgressCause` / `.TurnCeilingCause`
  optionally replace the sentinels reported through `context.Cause`. The
  layer that owns the timeouts is the only one that knows the NUMBERS,
  and a relay that tells its user "no output for 2m0s" needs that
  sentence on the cause rather than re-derived wherever it is rendered.
  A replacement is honoured only if it still satisfies `errors.Is` on
  the sentinel it replaces; otherwise it is ignored, so the cross-relay
  classification promise cannot be broken by a custom cause.

## [0.16.3] - 2026-09-09

### Fixed

- `client.TurnLiveness`: the no-progress timer could lose a race it
  should have won — it fires, then a progress update lands before the
  callback takes the lock — and report a working turn as wedged.
  Re-checked against the last progress instant, so such a turn is given
  the remainder of its window instead of being cut.

## [0.16.2] - 2026-09-09

### Fixed

- `client.AgentProc.Prompt` now sends `session/cancel` when its context
  is cancelled. Abandoning the JSON-RPC request only stopped the CLIENT
  waiting — the agent never heard about it and its in-flight tool kept
  running. Measured in the wild: a relay gave up on a turn at 10m00s and
  the agent went on writing files for another minute. Relays that
  cancelled explicitly (on a superseding message) were unaffected; every
  timeout path was not.

## [0.16.1] - 2026-09-09

### Changed

- `client.TurnLiveness`: the optional `MaxTurnDuration` ceiling is now a
  real context deadline rather than a second timer. It needs no reset,
  its cause still propagates, and — unlike a bare cancel — the cap is
  visible to anything downstream that asks `ctx.Deadline()`.

## [0.16.0] - 2026-09-09

### Added

- `client.StartTurnLiveness` / `client.TurnLiveness`: bound a prompt turn
  by PROGRESS instead of wall-clock. `Wrap` decorates the session's
  `SessionUpdateSink`; agent message/thought chunks and
  `tool_call` / `tool_call_update` reset a no-progress clock, everything
  else (plans, available commands, mode changes — the frames a wedged
  agent's harness keeps emitting) does not. The returned context is
  cancelled with cause `ErrNoProgress`, or `ErrTurnCeiling` for the
  OPT-IN, off-by-default absolute cap `MaxTurnDuration`; the returned stop
  func cancels with a plain `context.Canceled`, so a relay can tell a
  wedged turn from a superseded one and say so.

  This replaces the plain `context.WithTimeout(parent, 10m)` every relay
  had. A wall-clock cap punishes exactly the turns working hardest: a
  zulip-acp turn was killed at 10m00s while its agent was mid-tool-call,
  and the tool went on writing files a minute after the relay gave up.
  The classifier is exported as `client.IsProgress` so consumers do not
  reimplement it. Named for the condition it detects, NOT "idle" —
  `state.Config.IdleTimeout` is session GC and unrelated.

## [0.15.0] - 2026-09-08

### Added

- `client.Caps.Image` and `client.Caps.Audio`: the ACP
  `agentCapabilities.promptCapabilities.image` / `.audio` flags, parsed
  at initialize alongside `embeddedContext`. A relay that ingests an
  inbound attachment needs to know whether it may put an image in front
  of the model as a `ContentBlock::Image` or must fall back to naming
  the file on disk; without this the answer was unreachable and every
  relay would have had to re-parse the initialize envelope itself.

### Fixed

- `schedule`: the "not yet due" branch of `Store.due` was covered only
  by map-iteration luck, so the 100% coverage gate failed at random.
  Driven deterministically now.

## [0.14.0] - 2026-09-08

### Added

- `skills.LoadBuiltinIn`: extract an embedded bundle into a directory the
  APP owns instead of `$TMPDIR`. A relay hands the agent absolute skill
  paths and promises they are stable for the session; a relay that
  re-execs itself in place on a self-update broke that promise, because
  the extraction root was keyed to the process's temp directory — and
  nothing ever removed the old roots, so they accumulated one per
  released version (784 leaked directories on one live host). When a base
  is supplied, stale generations of the same app are garbage collected,
  in the new location and in the legacy `$TMPDIR` one. `LoadBuiltin` is
  unchanged for callers that pass nothing.

## [0.13.0] - 2026-09-08

### Fixed

- `mcphost`: an agent silently lost **every** loopback tool for the rest of its
  session whenever the consumer re-execed itself in place. Observed live: a
  relay self-updated mid-session and the agent's `mcp__relay__*` calls returned
  "tool not found" from then on, so a promise it had made to schedule a
  follow-up had no mechanism behind it. Four independent causes, all fixed:
  the socket path was a fresh `MkdirTemp` on every process start; `Close`
  unlinked the socket and removed its directory; tokens were minted in memory,
  so the successor rejected the token the agent's redirector already held; and
  the redirector was a one-shot pipe that exited when the socket went away.
- `mcphost`: `Close` no longer hangs. Closing the listener left accepted
  connections open, and an attached redirector holds its connection open
  indefinitely, so `wg.Wait` never returned. Shutdown now drops live
  connections.

### Added

- `mcphost.Config.Dir` pins the socket to a caller-supplied fixed directory
  instead of a fresh `MkdirTemp` one. The directory is created if missing and
  tightened to 0700, and is never removed by `Close`.
- `mcphost.Host.ExportTokens` / `SeedTokens` carry the sessionKey→token
  registry across an exec as an opaque env-safe blob. Environment only —
  deliberately never disk, which would create a new secret at rest.
- `mcphost.Host.CloseForExec` shuts down without unlinking the socket, for the
  reload path; `Close` remains the real-shutdown path and cleans up.
- The redirector is now a thin **reconnecting** proxy: it redials on a 50ms→2s
  schedule, gives up after ~30s and then exits (so the agent sees a dead server
  rather than a hung one), and **replays `initialize`** on each new connection
  because the host's MCP state is per-connection. A request in flight when the
  connection dropped is failed back with a JSON-RPC error rather than replayed,
  so a `tools/call` side effect is never duplicated. The agent sees exactly one
  answer per request id: a response the proxy is no longer waiting for — the
  host answered, then died before the write side noticed — is dropped rather
  than delivered alongside the error already sent for that id.
- `mcphost.Listen` refuses to bind over a socket a live process is still
  serving, while still clearing a genuinely stale one.

All of the above is additive: consumers that do not set `Config.Dir` are
unaffected.

## [0.12.3] - 2026-09-04

### Fixed

- `remotefs`: doc comments named exported fields (`SSH.Timeout`,
  `SSH.TransferTimeout`) that do not exist, and described `Local` as
  three no-ops when `Fetch` is the identity.

## [0.12.2] - 2026-09-04

### Fixed

- `remotefs`: a timed-out transfer named the control-operation deadline
  ("timed out after 30s") instead of its own.
- `remotefs`: when the second process fails to start, the pipe's read end
  is released before waiting on the first. The writer was left blocking
  on a full pipe buffer until the transfer deadline instead of taking an
  immediate EPIPE — invisible for a small payload, minutes for a real one.

## [0.12.1] - 2026-09-04

### Fixed

- `remotefs`: a transfer no longer shares a `mkdir`'s deadline — `Push`
  and `Fetch` are bounded by `DefaultTransferTimeout` (5m, settable with
  `WithTransferTimeout`), because a hundred megabytes over a domestic
  uplink is minutes and 30s was failing healthy copies.
- `remotefs`: when both ends fail, the local tar is quoted alongside the
  remote's message. A local tar dying mid-stream makes the REMOTE one
  fail on a truncated archive, and reporting only the far side blamed
  the wrong machine.
- `remotefs.Fetch`: follows symlinks on the remote (`tar -h`) — an agent
  that wrote through a link produced a dangling one here — and cleans
  the path before splitting it.

## [0.12.0] - 2026-09-04

### Added

- `remotefs`: provision relay-side paths on the host where the ACP agent
  actually runs. A relay that spawns its agent over ssh
  (`--agent-cmd "ssh -T box fir --mode acp"`) hands the agent absolute
  paths — the session cwd and any staged prompt files — that exist only
  on the relay's own disk; the agent takes `cwd` as-is with no stat and
  no mkdir, so it silently falls back to `$HOME` and every staged file is
  missing, with nothing anywhere reporting an error. `remotefs.New(host)`
  returns a `Provisioner` whose `Mkdir` and `Push` make those paths real
  over there first; `remotefs.Local` is the no-op for a local agent and
  the correct value when no remote is configured. ssh runs in BatchMode
  with a bounded timeout, is invoked as argv (no local shell), and quotes
  every path crossing the remote login shell. `Push` streams a tar over
  ssh rather than using scp, whose remote-path handling changed with
  OpenSSH 9 such that no single quoting discipline is correct for both.
  `Fetch` is the other direction — a file the AGENT produced, on its
  disk, made readable here — because an agent that writes an attachment
  for the relay to upload writes it over there.

## [0.10.0] - 2026-09-02

### Added

- `statusline.Status.Model` and `statusline.ShortModelName`: the compact
  model label shown next to the provider emoji. `ShortModelName` derives it
  from a fully qualified `<provider>/<model>` id by dropping the provider
  prefix, trailing `-YYYYMMDD` / `-latest` / `-preview` decorations and a
  leading vendor echo already carried by the emoji (`claude-`,
  `anthropic-`), rewriting version dashes between digits as dots, then
  lowercasing and capping to `MaxFieldRunes` — e.g.
  `anthropic/claude-opus-4-5-20251001` → `opus-4.5`. Meaningful family
  prefixes (`gpt-`, `gemini-`, `grok-`, `llama-`, `deepseek-`) are kept.

### Changed

- `statusline.Segments` now emits the provider emoji and model name as ONE
  space-joined segment (`🏛️ opus-4.5`) rather than the emoji alone, so a
  relay joining with `" • "` renders `🏛️ opus-4.5 • steady • 2/5`. Either
  half alone degrades to just that half; a `Status` with no `Model` renders
  exactly as before.

## [0.9.1] - 2026-09-01

### Fixed

- `command.Scheduler` gains `CanSchedule()`, and `Broker.scheduler` is now the
  single gate for the whole scheduling surface — `!help`, the commands,
  `!status` and the MCP tools. A relay that implements `Scheduler` but has the
  feature switched off (zulip-acp without `relay_mcp`) no longer advertises
  commands nothing can serve.

## [0.9.0] - 2026-09-01

### Added

- **`relaytool`: the agent→relay loopback.** Exposes a relay's own bot
  interface to the ACP agent as self-hosted MCP tools, so the agent can drive
  the relay from inside a turn. ACP has no agent-initiated message and a
  relay's streaming sink is bound per turn, but an MCP tool call runs
  agent→client — so the loopback is the correct mechanism and needs no
  protocol extension. Tools: `status`, `list_models`, `set_model`,
  `new_session`, and (capability-gated) `post`, `schedule`, `list_schedules`,
  `unschedule`.
- **`schedule`: durable, conversation-scoped scheduled prompts.** A prompt
  armed here re-enters the conversation it was created in — same conv, same
  session, full history — and its answer streams back through the relay's
  ordinary path. Host cron cannot do that, which is the whole reason this
  exists; host chores stay in host cron. Runaway control is first-class and on
  by default: `MaxDepth` bounds a schedule→turn→schedule chain (so every chain
  terminates), `MaxPerConv` / `MaxTotal` bound breadth, `MinInterval` floors a
  repeat, and a missed window is skipped rather than replayed.
- `command.Scheduler.CanSchedule()`: a type assertion can only say a relay
  *could* schedule, not that the operator switched it on. Everything —
  `!help`, the commands, `!status` and the MCP tools — gates on this one
  answer, so a relay with scheduling implemented but disabled advertises
  nothing.
- `command.Poster` and `command.Scheduler`: optional `Controller`
  capabilities, in the same shape as `TurnStopper`. A relay that answers one
  HTTP request per turn (poe-acp) cannot speak out of band, so it implements
  neither and the corresponding tools are never advertised.
- `command`: `!schedules` and `!unschedule <id>`, so a human can see and kill
  what the agent has armed. Registered only when the `Controller` implements
  `Scheduler`.
- `command`: the session controls are now exported **actions** — `Status`,
  `ModelList`, `SelectModel`, `NewSession`, `Post`, `Schedule`,
  `ScheduleList`, `Unschedule` — and the `!` handlers are thin renderers over
  them. This is what lets the chat surface and the MCP surface be one
  implementation with two front ends rather than two implementations that
  drift.

### Notes on what is deliberately absent

- **No `stop` tool.** An agent cancelling its own in-flight turn either does
  nothing or kills the very turn whose tool call asked for it, leaving the
  result undeliverable. There is no coherent reading, so there is no tool.
- **`new_session` is deferred**, not immediate: resetting a session cancels
  the turn in flight, which is the same foot-gun. The tool records the intent
  and the relay applies it via `Tools.EndTurn` once the turn is over — same
  `Controller`, same implementation, honest timing.
- **`post` has no target parameter.** The conversation comes from the
  mcphost session key, bound server-side from the connection token. An agent
  that could post into arbitrary channels would be a realm-wide megaphone for
  anything that can prompt-inject it, so in v1 that is not a config toggle —
  it is not expressible.

## [0.8.0] - 2026-09-01

### Added

- **`command`: the shared relay chat-command surface**, promoted from
  `poe-acp/internal/command` so `poe-acp` and `zulip-acp` stop carrying two
  copies of the same 650-line broker. Covers the `!login` family and its
  two-call `_meta.auth.interactive` bridge, `!help` / `!status` /
  `!model [filter|id]` / `!new`, the undocumented back-compat aliases
  (`!models`, `!relay`, `!bot`, `!whoami`, `!reset`, `!cancel-login`), and the
  curated agent-command passthrough allowlist. Sigils `/`, `!` and `.` are
  accepted on input; `!` is the `DisplaySigil`. Rendering stays in this
  package: Poe, Zulip and Slack all read CommonMark-ish markdown and the
  strings are legal in all three verbatim.
- `command.TurnStopper`: an optional Controller capability enabling `!stop`.
  A Controller that does not implement it leaves `!stop` unrecognised, so the
  text forwards to the agent unchanged — only a relay that streams a turn has
  something to interrupt. Deliberately **not** spelled `!cancel`, which
  `!login cancel` / `!cancel-login` already own.
- `command.SessionStatus` gains optional `ConvID`, `StateDir`, `Where` and
  `TurnRunning` fields for relays that give a conversation its own identity,
  directory and place. The renderer prints only what is set, so a controller
  that leaves them empty produces the same output as before.
- `command.StripSigil`, exported for relays that must pre-filter by surface
  before the broker sees a message (zulip-acp passes Zulip's `/me`, `/poll`
  and `/todo` through untouched).

### Changed

- `command` names are matched case-insensitively on the verb only; the
  argument keeps its case, since a model id is a literal the agent must match.
- `IsCommand` is a `*Broker` method rather than a package function: whether
  `!stop` is a command depends on the wired Controller.

## [0.7.0] - 2026-08-29

### Added

- `(*client.AgentProc).Done()` / `.Err()`: agent-process liveness. A single
  reaper goroutine owns `cmd.Wait`, publishes the classified exit
  (`ErrAgentClosed` for a deliberate `Close`, `ErrAgentExited` for a clean
  self-exit, the `*exec.ExitError` otherwise) and closes `Done`. Relays can
  now notice an agent that died out from under them instead of failing every
  turn with `broken pipe`.

### Fixed

- `(*client.AgentProc).Close` no longer starts a second `cmd.Wait` racing the
  reaper; it consumes the reaper's result via `Done`.
- A child that dies during the ACP handshake is now reaped instead of leaking
  a zombie: the reaper starts as soon as the process does.

## [0.6.0] - 2026-08-28

### Added

- `client.AgentProc.NewSessionWithMeta`: create a session with extra `_meta`
  entries on the `session/new` request, for create-time placement/routing
  hints an agent understands (e.g. a `host` entry telling a
  tmux-multiplexing agent which SSH host to run the session's pane on).
  `NewSession` delegates to it with no extra entries, so the wire shape is
  unchanged for existing callers: `_meta` stays absent unless system-prompt
  blocks or extra entries are supplied. The reserved `session.systemPrompt`
  key remains owned by `systemPromptBlocks` and wins over a same-named
  extra entry.

## [0.5.0] - 2026-08-27

### Added

- `statusline.MaxTrailingFieldRunes` (36): a wider cap for the LAST status-line
  segment (the live activity/tool label). Earlier fields stay at
  `MaxFieldRunes` (12) so the header keeps its mobile-safe width.

## [0.4.0] - 2026-08-02

### Added

- `client.Config.SecretEnvNames` and `client.Config.Secrets`: declare the
  relay's own secrets so `Start` scrubs them from the spawned agent's
  environment before the child ever runs. `SecretEnvNames` drops by variable
  name; `Secrets` drops by literal value whatever the variable is named
  (empty strings ignored). The mechanism lives next to the `Env` footgun it
  closes: when `Env` is nil ("inherit `os.Environ()`") and any secret is
  declared, `Start` now materialises, scrubs, and assigns `cmd.Env`
  explicitly — leaving it nil would inherit the full environment *including*
  the secrets, a silent no-op in exactly the case that matters most. Only
  explicitly-declared names/values are dropped; provider credentials the
  agent legitimately needs (e.g. `ANTHROPIC_API_KEY`, `POE_API_KEY`) are
  untouched. Backwards compatible: a caller that sets neither field gets
  today's behaviour exactly (nil `Env` stays nil, non-nil `Env` passes
  through unchanged).

### Changed

- Bump `github.com/coder/acp-go-sdk` v0.12.2 → v0.13.5 and
  `github.com/kfet/covgate` v0.1.0 → v0.1.2.
- Model handling now speaks both generations of the ACP wire protocol. The
  SDK's v0.13 release removed the unstable per-session model API
  (`SessionModelState`, `session/set_model`) in favour of generic session
  config options. `client` prefers the new style — the `session/new` /
  `session/resume` `configOptions` entry whose category is `"model"`, set
  via `session/set_config_option` — and falls back to the old `"models"`
  object plus the `session/set_model` RPC for older agents (e.g. `fir`
  pinned to acp-go-sdk v0.6.3). The public API (`client.ModelInfo`,
  `AgentProc.Models`, `AgentProc.SetModel`, `AgentProc.ProbeModels`) is
  unchanged.

## [0.3.0] - 2026-07-06

### Added

- Add `mcphost`: generic session-scoped MCP-over-unix-socket host with
  per-session token auth (extracted from poe-acp).
- New `mcphost` package: a generic, self-hosted MCP server that a consumer
  advertises to an ACP agent as a stdio MCP server. It owns a per-process
  unix socket (private 0700 dir, 0600 sock, stale cleanup), a token →
  session-key registry (server-side, unspoofable), the MCP JSON-RPC loop,
  and dispatch to consumer-registered tools via `Host.Tool`. Includes the
  dumb redirector entrypoint (`RunRedir` / `MaybeRunRedir`) with a preamble
  framing identical to poe-acp's original `mcpattach`. Zero consumer-specific
  logic; tool names/schemas/behaviour are supplied by the consumer. Extracted
  from poe-acp for reuse across relays.

## [0.2.6] - 2026-06-14

### Added

- Ambient-participation substrate in `state.Manager` (originated in slack-acp's
  ambient-threads design; `poe-acp` gets these for free):
  - `Known(key)` — restart-stable membership check, backed by the on-disk cwd
    (the in-memory map is empty after a restart but cwd dirs survive). Default
    cwd layout only; memory-only when a custom `CwdFor` is set.
  - `Checkpoint(key)` / `SetCheckpoint(key, value)` — an opaque per-conversation
    string persisted under the cwd (atomic write-temp+rename). The relay owns
    its meaning (e.g. last-processed external event id) for dedup + gap
    detection; the Manager never interprets it.
  - `Config.SystemPromptForKey func(key string) string` — conversation-keyed
    system-prompt resolver, evaluated at session creation; takes precedence over
    `SystemPromptProvider`/`SystemPrompt`. Enables per-conversation persona.
- `client.PromptAbstainable` + `AbstainResult` — generic *decline* construct on
  top of `ValidatingSink`: runs a prompt and, if the complete message (trimmed)
  equals a sentinel or is empty, suppresses delivery entirely (posts nothing);
  otherwise flushes downstream. The prompt always reaches the session, so the
  agent stays caught up even when it stays silent. Transport-agnostic; no tool
  plumbing.

## [0.2.5] - 2026-06-14

### Added

- `client.Config.MCPServersForSession func(cwd string) []acp.McpServer` — an
  optional hook letting a client supply per-session MCP servers in
  `session/new` and `session/resume` (e.g. a client-hosted stdio tool server),
  without changing the `NewSession` signature. Nil (default) preserves the
  previous behavior (empty MCP server list).

## [0.2.4] - 2026-06-12

### Added

- Generic *refuse-LLM-output* construct in `client`: `ValidatingSink`, `PromptValidated`, `Validator`/`ValidatorFunc`, `RefuseConfig`, `RefuseResult`. A transport-agnostic way for an ACP client to validate an agent's complete visible message and, on refusal, re-prompt the agent with a short reason to regenerate — before the user ever sees it. `ValidatingSink` buffers `AgentMessageChunk` updates (thoughts/tool-calls/plans still stream live) so rejected output is never delivered; `PromptValidated` runs the refuse/regenerate loop with a `MaxRefusals` cap and an optional deterministic `Fallback` transform so a turn can never wedge against a stubborn model.

## [0.2.3] - 2026-06-07

### Added

- `AgentProc.ReleaseSession(ctx, sid)` — issues the `session/release` ACP RPC so a relay can explicitly tear down an in-memory agent session (freeing its extension/MCP subprocesses) without killing the whole agent process. Plus `SessionNotFoundCode` (-32001, the shared agent/relay contract code) and `IsSessionNotFound(err)` helper so relays can detect a released/reaped session — returned by the agent from prompt/release/etc. on an unknown session — and transparently re-create it.

## [0.2.2] - 2026-06-02

### Added

- `AgentProc.AvailableCommands() []CommandInfo` — snapshot of the agent's advertised slash-command catalog, captured from `availableCommandsUpdate` session notifications as they arrive (consistent with how `Models`/`Caps`/`AuthMethods` are snapshotted). Lets a relay enumerate and validate agent commands (e.g. to expose `/reload` as a chat command) without re-implementing the notification plumbing. New `CommandInfo{Name, Description}` type.

## [0.2.1] - 2026-05-28

### Added

- `terminal.State.TakePending(toolCallID)` — atomic check-and-remove of a pending terminal, so agents can tell on a tool-end event whether the client terminal already rendered the output and skip emitting duplicate text.

## [0.2.0] - 2026-05-28

### Added

- `terminal` package — agent-side ACP terminal driver. Exports a narrow `Conn`
  interface (the terminal subset of the agent-side connection), a `State` that
  tracks one session's foreground and background terminals (safe for concurrent
  use), and operations `Exec` (foreground with optional timeout), `StartBackground`
  / `BackgroundOutput` / `KillBackground`, and `CleanupPending` / `CleanupBackground`.
  Foreground timeouts surface as `*TimeoutError` and context cancellation as
  `ErrAborted`. Extracted from fir's ACP mode so any ACP agent can delegate shell
  execution to a terminal-capable client. 100% covered.

## [0.1.4] - 2026-05-27

### Added

- `statusline` package — wire contract for the `dev.acp-kit.status-line/v1` ACP extension. Exports `ExtensionID`, `MaxFieldRunes`, `Status`, `ProviderEmoji` / `ProviderEmojiForModel`, `ParseMeta`, `Segments`, and `CapRunes`. Relay-specific renderers (markdown vs Slack mrkdwn, animated vs static) stay in each consumer; this is just the shared core. Replaces the duplicated `internal/statusline` packages in poe-acp and slack-acp; both should now import `github.com/kfet/acp-kit/statusline` and keep only their local Header/Spinner.

### Changed

- Doc comments and tests in `client` now reference the new `dev.acp-kit.status-line/v1` extension id (was `dev.poe-acp.status-line/v1`). The old id is dead — consumers must rename.

## [0.1.3] - 2026-05-27

### Fixed
- `client.AgentProc.ResumeSession` now decodes the response into
  `acp.ResumeSessionResponse` (was `json.RawMessage`) and caches
  `resp.Models` into the agent's model state under the lock,
  mirroring `NewSession`. Previously, `Models()` returned empty data
  on resumed sessions even though the agent sent a full model list.

## [0.1.2] - 2026-05-26

### Added
- `client.Config.ClientMeta` — extra entries merged into outgoing
  `clientCapabilities._meta` at Initialize. Lets consumers advertise
  support for custom ACP extensions (e.g.
  `dev.poe-acp.status-line/v1`) without forking the handshake.
- `client.Caps.Extensions` — parsed agent-side `_meta` entries from
  `agentCapabilities._meta`, with the kit-owned `session.systemPrompt`
  key filtered out (still surfaced via `Caps.SystemPrompt`). Lets
  consumers probe for advertised extensions by key.

### Changed
- `client.Caps` is now uncomparable (contains a map field). Callers
  using `== Caps{}` must switch to field-by-field checks. No effect
  on struct-literal construction. `poe-acp` and `slack-acp` only
  construct `Caps`; the only equality call site was the kit's own
  `TestParseHelpersIgnoreGarbage`, updated in this release.

## [0.1.1] - 2026-05-24

### Added
- `client.ReadOnlyPermissions` and `client.DenyAllPermissions` — built-in
  policies promoted from `poe-acp`. (The published v0.1.0 tag was cut before
  the implementation landed; v0.1.1 is the first tag that actually carries
  this code.)

### Changed
- Internal cleanup: collapsed the per-call-site `must*` panic helpers in
  `client` and `attachments` into a single `mustNot(err, label)` per
  package. No public API impact.

### Removed
- `client/auth` sub-package. The `AuthMethod` and `AuthResult` types it
  defined are now declared directly in the `client` package; the names
  consumers used (`client.AuthMethod`, `client.AuthResult`) are unchanged.
  Direct importers of `github.com/kfet/acp-kit/client/auth` would break,
  but neither `poe-acp` nor `slack-acp` imported it.

## [0.1.0] - 2026-05-22

### Added
- Initial extraction of shared ACP relay primitives from `poe-acp` and `slack-acp`.
- `client` — stdio ACP child process client (`Start`, sessions, prompts, caps, model selection, auth, fs callbacks). Built-in permission policies: `AllowAllPermissions`, `ReadOnlyPermissions` (heuristic — rejects titles containing write/edit/bash/exec/run/delete/rm), `DenyAllPermissions`.
- `client/auth` — auth method/result schema.
- `state` — conversation-key → ACP-session manager with stable cwd allocation, best-effort resume, idle GC, and two-regime system-prompt fallback.
- `attachments` — `os.Root`-sandboxed attachment store + ACP `ResourceLink` / embedded text `Resource` block builders.
- `skills` — embedded + host fir-style skill loader and `<available_skills>` catalog formatter.
- `sysprompt` — base/extra/catalog composer with disabled toggle.
- `paths` — XDG state/config path resolvers.
- `log` — opt-in `atomic.Bool` debug logger.
- `Makefile`, `.covignore`, and `make`-driven 100% coverage gate via covgate. `make` runs `fmt`, `tidy`, `vet`, race+cover, e2e, and license check.
