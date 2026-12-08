# acp-kit backlog

Known problems and deferred work. Each entry states the defect, the
evidence, and what a fix would have to do — not a vague wish.

## `skills.LoadBuiltinIn` prunes other processes' extractions

`LoadBuiltinIn` sweeps its parent directory (and the legacy `$TMPDIR`
location) with `keep=""` for the current generation, removing every
`<relay>-*` extraction it did not just create. Its doc justifies this by
asserting that this process is the only live owner of those directories.

That assertion is false on a multi-relay host. Several `poe-acp` workers
— different bots, different versions, staged updates — run co-located and
share `$TMPDIR`. A newly started worker's sweep deletes the extraction a
co-located, not-yet-updated worker is still reading skills out of.

A fix has to stop treating "not mine" as "dead". Options: keep any
generation whose directory is still open/mtime-fresh, take a per-directory
lock for the lifetime of the owning process, or drop the legacy `$TMPDIR`
sweep entirely and prune only under the caller's own state dir (where
ownership really is exclusive).

Not urgent: the state-dir move in v0.14.0 means new versions no longer
land in `$TMPDIR` at all, so the blast radius shrinks with every host
that updates.

- mcphost redir: while the host is down and the proxy is redialling
  (holding p.mu, up to redirGiveUp=30s), an agent closing stdin is not
  noticed, so the redirector lingers until the agent's terminate grace
  kills it. Found by interop/TestHostRestart; harmless but slow.

## ACP features not yet surfaced by the relays (reviewed 2026-12-07)

- Plan operations (`clientCapabilities.plan`): opting in means sinks must
  render `plan_update` (checklist or Markdown, keyed by `planId`) and
  `plan_removed`. Until the relays do, the kit does not advertise it and
  agents keep sending legacy `plan` checklists.
- Subagent sessions (`clientCapabilities.subagents`): child-session
  updates arrive under a sessionId the kit does not track and are dropped.
  Needs routing child ids to the parent's sink and a rendering for
  `subagent_update` / `session_message`.
- Session compaction (`clientCapabilities.session.compaction`): could show
  "context compacted" with the retained summary in the status line.
- Elicitation (form/url): needs a chat form flow; URL mode could reuse the
  login URL path.
- Boolean config options + `speed` category: `SetConfigOption` takes a
  string value; a `!fast` toggle needs a boolean setter and the
  `session.configOptions.boolean` opt-in.

