// Package command is the shared chat-command surface every relay puts
// in front of an ACP agent: it brokers interactive OAuth login
// (bridging one chat turn into the agent's _meta.auth.interactive
// two-call protocol) and the session-control commands (!status,
// !model, !new, !stop, !help).
//
// The user-facing surface is deliberately small: !help, !status,
// !model [filter|id], !new, !stop, !schedules, !unschedule <id>,
// !login [provider|cancel], and — where the agent and relay support it
// — !mcp login <server>|cancel (see mcplogin.go). Older spellings (!models, !relay, !bot,
// !cancel-login, !whoami, !reset) still work as undocumented aliases
// so nothing a user has learned ever breaks.
//
// # Two front ends, one implementation
//
// The same session controls are reachable two ways: the `!command` a
// human types, and the self-hosted MCP tools an agent calls mid-turn
// (acp-kit/relaytool). Both go through the exported ACTIONS in
// actions.go — Status, ModelList, SelectModel, NewSession, Post,
// Schedule, ScheduleList, Unschedule. The `!` handlers are renderers
// over those actions and nothing more. Do not add a command that talks
// to the Controller directly: that is how the two surfaces drift, which
// is the exact failure this package was created to fix.
//
// # What lives here and what does not
//
// Everything surface-independent: sigil handling, command
// classification, the login state machine, the passthrough allowlist,
// and the rendering — which stays shared because Poe, Zulip and Slack
// all read CommonMark-ish markdown and the strings are legal in all
// three verbatim. Duplicating identical prose per relay would recreate
// exactly the fork this package exists to remove. When a surface
// genuinely needs different markup, THAT is the moment to introduce a
// renderer interface, and not before.
//
// What does not live here: anything that knows how a message arrives
// or is posted. The relay owns delivery, gating (who may speak to the
// bot), and any surface-specific pre-filter — e.g. zulip-acp must let
// Zulip's own /me, /poll and /todo widgets through untouched before
// the broker ever sees them, using the exported StripSigil helper.
//
// # Login
//
// Each conversation can have at most one in-flight login. The first
// login command (e.g. "!login anthropic") calls the agent's
// authenticate to produce a URL; the next user turn from the same
// conversation submits the pasted redirect URL. The actual blocking on
// user input happens inside the agent, parked across turns; the relay
// remembers which conversation has a pending login for which method.
// A login can also finish out of band (device code, a browser on the
// agent host): when the agent supports it, the broker waits for that in
// the background and posts the result (see loginwait.go).
//
// # Sigils
//
// Commands accept the sigils "/", "!", and "." but user-facing prose
// suggests "!" (DisplaySigil). Poe's chat client intercepts
// "/"-prefixed messages as native slash commands and rejects unknown
// ones before they reach the bot; Zulip's slash commands are handled
// client-side against /json/command and never reach a bot at all,
// while /me, /poll and /todo DO arrive as messages or widgets. So "/"
// is unsafe to advertise on either surface, and "!"/"." pass straight
// through on both.
package command

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/kfet/acp-kit/client"
)

// Authenticator is the agent-side surface the broker depends on. The full
// *client.AgentProc satisfies it.
type Authenticator interface {
	AuthMethods() []client.AuthMethod
	Authenticate(ctx context.Context, methodID, id, redirect string, cancel bool) (client.AuthResult, error)
}

// Controller is the per-conversation session-control surface used by
// the non-auth commands (!status, !model, !new). Each relay implements
// it over whatever it uses for session state. Optional: if nil, those
// commands report unavailable. The dependency edge is one-way — a
// relay's session layer never imports this package.
//
// convID is an OPAQUE, relay-chosen conversation token. The broker
// only ever hands it back; it never parses it and never assumes it is
// stable. Implementations are free to re-key the underlying session or
// identity behind it — zulip-acp's ResetSession retires a journal entry
// and allocates a fresh conversation id, which the broker neither sees
// nor needs to.
type Controller interface {
	AvailableModels() (models []client.ModelInfo, currentID string)
	// SetModelOverride gets modelID as the user gave it: an exact id or a
	// selector (see IsSelector). The agent accepts exact ids only.
	SetModelOverride(convID, modelID string) error
	ResetSession(convID string) error
	StatusFor(convID string) SessionStatus
	AgentCommands() []client.CommandInfo
	RelayInfo(convID string) RelayInfo
}

// ContextStatusReporter is the OPTIONAL Controller refinement behind
// `!status` that sees the command's context. A relay can carry the
// sender there, so the status can show the sender's own session when a
// conversation has one session per user (zulip-acp's session_scope
// "thread_user"). When the Controller implements it, the broker calls
// it in place of StatusFor and RelayInfo. acp-kit/convo's Controller
// implements it.
type ContextStatusReporter interface {
	StatusForContext(ctx context.Context, convID string) SessionStatus
	RelayInfoContext(ctx context.Context, convID string) RelayInfo
}

// TurnStopper is the OPTIONAL capability behind `!stop`. A Controller
// that implements it enables the command; one that does not leaves
// `!stop` unrecognised, so the text forwards to the agent as ordinary
// prose exactly as before.
//
// That conditionality is the point. Only a relay that streams a turn
// has anything to interrupt: poe-acp answers one HTTP request per turn
// and has no in-flight turn a later message could reach, while
// zulip-acp streams into an editable message and very much does.
// Advertising a command that cannot work on half the relays would be
// worse than not having it.
//
// StopTurn reports whether it actually stopped something, so the reply
// can tell interrupting from doing nothing.
type TurnStopper interface {
	StopTurn(convID string) bool
}

// ContextTurnStopper is the OPTIONAL TurnStopper refinement that sees
// the command's context, so `!stop` can stop the sender's own turn when
// a conversation has one session per user. It only takes effect on a
// Controller that is also a TurnStopper (which enables `!stop`); the
// broker then calls it in place of StopTurn.
// acp-kit/convo's Controller implements it.
type ContextTurnStopper interface {
	StopTurnContext(ctx context.Context, convID string) bool
}

// stopper returns the Controller's TurnStopper capability, if it has
// one.
func (b *Broker) stopper() (TurnStopper, bool) {
	if b.ctrl == nil {
		return nil, false
	}
	ts, ok := b.ctrl.(TurnStopper)
	return ts, ok
}

// passthroughAllow is the curated set of agent-advertised commands the
// relay is willing to forward as chat commands (`!reload` → `/reload`).
// Kept deliberately small and safe: read-only, non-destructive, or
// explicitly account-scoped (logout) or config-reload (mcp) operations the user invokes
// directly. Commands outside this set never reach the agent via the
// command surface (the user's literal text still does).
var passthroughAllow = map[string]bool{
	"reload":    true,
	"logout":    true,
	"compact":   true,
	"session":   true,
	"changelog": true,
	"mcp":       true,
	"skills":    true,
}

// Deliberately NOT allowlisted, and not an oversight:
//
//   - resume, continue — the relay owns the conversation→session mapping.
//     Letting the agent switch its own session underneath the relay would
//     desync that mapping (the relay would keep prompting into a session
//     the agent has moved on from). !new is the supported way to change
//     session state. Do not "fix" this by adding them here.
//   - name, share, export — side-effecting or account/artefact-scoped
//     operations that make no sense driven from a Poe chat turn.

// SessionStatus is a race-free snapshot of a conversation's relay state.
// Every field is optional: the renderer prints only what is set, so a
// relay reports what it actually knows rather than padding the rest
// with plausible-looking blanks.
type SessionStatus struct {
	EffectiveModel  string // override if set, else the configured default
	DefaultModel    string
	OverrideModel   string // the !model choice, an exact id or a selector; "" when none is active
	Thinking        string
	HasSession      bool
	ModelsAvailable int

	// ConvID is the relay's own identifier for this conversation,
	// shown so a human can find its state on disk. Empty when the
	// relay has no such notion, or has not allocated one yet.
	ConvID string
	// StateDir is the conversation's working directory. Empty when the
	// relay does not give a conversation its own directory.
	StateDir string
	// Where renders the conversation in human terms — "#fleet >
	// \"hacking\"", "DM with Kfet". Empty when the surface has only one
	// place for a conversation to be.
	Where string
	// TurnRunning reports whether a turn is in flight right now. Only
	// meaningful on a relay that can tell; see TurnStopper.
	TurnRunning bool
	// ContextUsed and ContextSize are the tokens in the agent's
	// context window and its size, as the agent last reported them
	// (ACP usage_update). Zero when not reported.
	ContextUsed int
	ContextSize int
	// Cost is the cumulative session cost, pre-formatted (e.g.
	// "0.42 USD"); "" when the agent did not report one.
	Cost string
	// LastActivity is how long ago the conversation's session was last
	// used, pre-formatted (e.g. "4m10s"); "" when unknown.
	LastActivity string
}

// RelayInfo is a snapshot of relay-process realtime state, surfaced by
// the !relay chat command.
type RelayInfo struct {
	Version  string
	Uptime   string // pre-formatted (e.g. "3h2m1s"); "" if unknown
	AgentCmd string
	// AgentName and AgentVersion identify the agent, from the ACP
	// initialize response (agentInfo) or another source the relay
	// trusts. "" when unknown.
	AgentName       string
	AgentVersion    string
	ModelsAvailable int
	ActiveSessions  int    // live conv sessions tracked by the router
	SessionID       string // this conv's live agent session id; "" if none
	EffectiveModel  string // override if set, else configured default
}

// Broker tracks per-conversation pending logins.
type Broker struct {
	a    Authenticator
	ctrl Controller // optional; set via SetController for session commands

	post     Poster         // optional; see SetPoster
	sched    Scheduler      // optional; see SetScheduler
	filePost FilePoster     // optional; see SetFilePoster
	upload   UploadTargeter // optional; see SetUploadTargeter
	links    DownloadLinker // optional; see SetDownloadLinker

	extraHelp []string // relay-added !help bullets, see AddHelp

	mu      sync.Mutex
	pending map[string]pendingEntry // convID → in-flight login
}

// SetController wires the session-control surface (the router) used by
// !status/!model/!new. Call once at startup, after construction,
// to break the broker↔router construction cycle. Safe before any turns.
func (b *Broker) SetController(c Controller) { b.ctrl = c }

// AddHelp appends relay-supplied bullets (each a full "- `!x` — …\n"
// line) to !help, listed with the relay commands. Used for optional
// commands the broker does not own, e.g. acp-kit/update's HelpLine.
// Call at startup, before any turns.
func (b *Broker) AddHelp(lines ...string) { b.extraHelp = append(b.extraHelp, lines...) }

// Passthrough decides whether text is an allowlisted agent command and,
// if so, returns the prompt text to forward to the agent (e.g. "!reload"
// → "/reload"). ok=false means the turn is not a passthrough command and
// should be handled normally. The command must be both allowlisted and
// actually advertised by the agent. Requires a wired Controller.
func (b *Broker) Passthrough(text string) (rewritten string, ok bool) {
	if b.ctrl == nil {
		return "", false
	}
	body, has := stripSigil(strings.TrimSpace(text))
	if !has || body == "" {
		return "", false
	}
	body = foldVerb(body)
	name := body
	if i := strings.IndexByte(body, ' '); i >= 0 {
		name = body[:i]
	}
	if !passthroughAllow[name] || !b.agentHasCommand(name) {
		return "", false
	}
	return "/" + body, true
}

// agentHasCommand reports whether the agent currently advertises name.
func (b *Broker) agentHasCommand(name string) bool {
	for _, c := range b.ctrl.AgentCommands() {
		if c.Name == name {
			return true
		}
	}
	return false
}

// passthroughCommands returns the allowlisted commands the agent
// currently advertises, for display in !help.
func (b *Broker) passthroughCommands() []client.CommandInfo {
	if b.ctrl == nil {
		return nil
	}
	var out []client.CommandInfo
	for _, c := range b.ctrl.AgentCommands() {
		if passthroughAllow[c.Name] {
			out = append(out, c)
		}
	}
	return out
}

// pendingEntry is the per-conversation in-flight login state.
type pendingEntry struct {
	methodID string
	// authID is the opaque id returned by the agent on call 1; passed
	// back on call 2 / cancel so the agent can disambiguate concurrent
	// pending logins for the same methodID.
	authID string
	// sessionID is the ACP session a session-scoped login (`!mcp
	// login`) runs in; "" for a provider login.
	sessionID string
	// mcpServer is the MCP server being authorised; "" for a provider
	// login. It only changes the wording of the replies.
	mcpServer string
}

// retryHint is the command that starts this login over.
func (e pendingEntry) retryHint() string {
	if e.mcpServer != "" {
		return DisplaySigil + "mcp login " + e.mcpServer
	}
	return DisplaySigil + "login " + strings.TrimPrefix(e.methodID, "oauth-")
}

// authenticate makes call 2 or a cancel for this login, scoped to its
// session when it has one.
func (b *Broker) authenticate(ctx context.Context, e pendingEntry, redirect string, cancel bool) (client.AuthResult, error) {
	if e.sessionID != "" {
		// Only an mcp login sets sessionID, and startMCP only runs
		// when the Authenticator is a SessionAuthenticator.
		return mustSessionAuth(b.a).AuthenticateSession(ctx, e.sessionID, e.methodID, e.authID, redirect, cancel)
	}
	return b.a.Authenticate(ctx, e.methodID, e.authID, redirect, cancel)
}

// New constructs a Broker.
func New(a Authenticator) *Broker {
	return &Broker{a: a, pending: make(map[string]pendingEntry)}
}

// HasPending reports whether the conversation is waiting for a pasted
// redirect URL.
func (b *Broker) HasPending(convID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.pending[convID]
	return ok
}

// commandSigils are the leading characters that introduce a relay
// command. Poe's chat client intercepts "/"-prefixed messages as native
// slash commands and rejects unknown ones before they ever reach the
// bot, so a bare "/login" usually never arrives (and is flaky when it
// does — see docs). "!" and "." pass straight through untouched. We
// accept all three on input and echo DisplaySigil in user-facing prose.
const commandSigils = "/!."

// DisplaySigil is the command prefix shown in user-facing messages. It
// is deliberately not "/" so the suggested commands survive Poe's
// client-side slash-command interceptor.
const DisplaySigil = "!"

// StripSigil removes a single leading command sigil from t and reports
// whether one was present. Exported for relays that must apply a
// surface-specific policy BEFORE the broker sees a message — e.g.
// zulip-acp has to recognise Zulip's own /me, /poll and /todo, which
// unlike Zulip's client-side slash commands do arrive as real messages
// and widgets, and pass them through untouched.
//
// Whitespace is trimmed here, so callers need not.
func StripSigil(t string) (body string, ok bool) {
	return stripSigil(strings.TrimSpace(t))
}

// stripSigil removes a single leading command sigil from t (which must
// already be TrimSpace'd) and reports whether one was present.
func stripSigil(t string) (body string, ok bool) {
	if t == "" {
		return t, false
	}
	if strings.IndexByte(commandSigils, t[0]) >= 0 {
		return t[1:], true
	}
	return t, false
}

// foldVerb lower-cases the command WORD of a sigil-stripped body and
// leaves its argument exactly as typed.
//
// Command names are case-insensitive — "!NEW" and "!New" are "!new" —
// because a phone keyboard capitalises the first letter of a message
// by default, which would otherwise make every command typed at the
// start of a line silently fail. The argument must NOT be folded: a
// model id like "anthropic/Claude-Opus" is a literal the agent has to
// match, and case-folding it would break the one command that takes an
// id.
func foldVerb(body string) string {
	i := strings.IndexByte(body, ' ')
	if i < 0 {
		return strings.ToLower(body)
	}
	return strings.ToLower(body[:i]) + body[i:]
}

// isModelBody reports whether body is `model` or its `m` alias, bare or
// followed by a space and an argument. Only a space separates: `m\tx`,
// `me` and `msg` are not model commands.
func isModelBody(body string) bool {
	verb, _, _ := strings.Cut(body, " ")
	return verb == "model" || verb == "m"
}

// isLoginBody reports whether a sigil-stripped command body is one of the
// login-family commands.
func isLoginBody(body string) bool {
	return body == "login" || strings.HasPrefix(body, "login ") ||
		body == "logins" || // alias for "list"
		body == "cancel-login"
}

// isCancelLoginBody reports whether a sigil-stripped body aborts an
// in-flight login: the documented `login cancel`, or the undocumented
// `cancel-login` alias kept for backwards compatibility.
func isCancelLoginBody(body string) bool {
	if body == "cancel-login" {
		return true
	}
	rest, ok := strings.CutPrefix(body, "login ")
	return ok && strings.TrimSpace(rest) == "cancel"
}

// IsLoginCommand reports whether text is a login/logins/cancel-login
// command under any accepted sigil (/, !, .). Trims leading whitespace
// so users can paste the command after a thought.
func IsLoginCommand(text string) bool {
	body, ok := stripSigil(strings.TrimSpace(text))
	if !ok {
		return false
	}
	return isLoginBody(foldVerb(body))
}

// isSessionBody reports whether a sigil-stripped body is one of the
// session-control commands (handled only when a Controller is wired).
//
// `stop` is conditional on the TurnStopper capability — see there. Note
// the spelling: `cancel` is NOT an alias for it, because `!login
// cancel` and the older `!cancel-login` already own that word. A
// `!cancel` that sometimes aborted a login and sometimes killed a turn
// would be the worst possible ambiguity in the one command a user
// reaches for when something has gone wrong.
func (b *Broker) isSessionBody(body string) bool {
	if body == "stop" {
		_, ok := b.stopper()
		return ok
	}
	switch {
	case body == "status" || body == "whoami":
		return true
	case body == "relay" || body == "bot":
		return true
	case body == "models" || strings.HasPrefix(body, "models "):
		return true
	case isModelBody(body):
		return true
	case body == "new" || body == "reset":
		return true
	case body == "schedules" || body == "schedule":
		_, ok := b.scheduler()
		return ok
	case strings.HasPrefix(body, "unschedule"):
		_, ok := b.scheduler()
		return ok
	}
	return false
}

// IsCommand reports whether text is any relay command THIS broker
// handles (the login family, "help", or a session command), under any
// accepted sigil. A relay uses it to decide whether to route a turn to
// the broker instead of forwarding it to the agent.
//
// It is a method rather than a package function because the answer
// depends on the wired Controller: `!stop` is a command only where the
// relay can actually stop a turn.
func (b *Broker) IsCommand(text string) bool {
	body, ok := stripSigil(strings.TrimSpace(text))
	if !ok {
		return false
	}
	body = foldVerb(body)
	return body == "help" || isLoginBody(body) || b.isSessionBody(body) || b.isMCPLoginBody(body)
}

// Outcome is what the HTTP handler should render to the user. Exactly
// one of Text / URL / Error is set; Done is always implied (the auth
// turn never streams further chunks).
type Outcome struct {
	// Text is a plain message to stream as a Poe `text` event.
	Text string
	// URL, if non-empty, is the auth URL to surface to the user. Text
	// may also be set with prose preceding/following the URL.
	URL string
	// Instructions accompany URL.
	Instructions string
}

// Handle dispatches one user turn. Behaviour:
//
//  1. If the conversation has a pending login, non-command text is the
//     paste. When the agent announced _meta.auth.classify it decides
//     whether the text is one; if not, the text goes to the agent as
//     chat (see classify, notAPaste).
//  2. Otherwise interpret !login [provider|cancel] (and the older
//     !logins / !cancel-login spellings).
//
// Returns (nil, nil) if the turn is not auth-related and should be
// forwarded to the normal prompt path.
func (b *Broker) Handle(ctx context.Context, convID, text string) (*Outcome, error) {
	t := strings.TrimSpace(text)
	body, hasSigil := stripSigil(t)
	body = foldVerb(body)

	// Help is stateless and never collides with a pasted redirect URL
	// (those never carry a sigil), so it wins even mid-login.
	if hasSigil && body == "help" {
		return b.help(), nil
	}

	// Pasted redirect URL for an in-flight login wins over command parsing.
	if entry, ok := b.peek(convID); ok {
		// One login slot per conversation, so either cancel spelling
		// aborts whichever login is pending.
		if hasSigil && (isCancelLoginBody(body) || isMCPCancelBody(body)) {
			return b.cancel(ctx, convID, entry)
		}
		if c, ok := b.classifier(); ok && !hasSigil && t != "" {
			return b.classify(ctx, c, convID, entry, t)
		}
		return b.complete(ctx, convID, entry, t)
	}

	if !hasSigil {
		return nil, nil
	}

	switch {
	case isCancelLoginBody(body) || (isMCPCancelBody(body) && b.mcpLoginAvail()):
		return &Outcome{Text: "No login in progress."}, nil
	case b.isMCPLoginBody(body):
		return b.startMCP(ctx, convID, mcpServerArg(body))
	case body == "login" || body == "logins":
		return b.list(), nil
	case strings.HasPrefix(body, "login "):
		// body has a provider arg: "login <provider>".
		rest := strings.TrimSpace(strings.TrimPrefix(body, "login"))
		return b.start(ctx, convID, rest)
	case body == "relay" || body == "bot":
		// Undocumented aliases: !relay folded into !status.
		return b.status(ctx, convID), nil
	case body == "status" || body == "whoami":
		return b.status(ctx, convID), nil
	case body == "models" || strings.HasPrefix(body, "models "):
		// Undocumented alias: !models folded into !model.
		return b.models(strings.TrimSpace(strings.TrimPrefix(body, "models"))), nil
	case isModelBody(body):
		_, arg, _ := strings.Cut(body, " ")
		return b.model(convID, strings.TrimSpace(arg)), nil
	case body == "new" || body == "reset":
		return b.reset(convID), nil
	case body == "schedules" || body == "schedule":
		return b.schedules(convID), nil
	case strings.HasPrefix(body, "unschedule"):
		return b.unschedule(convID, strings.TrimSpace(strings.TrimPrefix(body, "unschedule"))), nil
	case body == "stop":
		return b.stop(ctx, convID), nil
	default:
		// Sigil-prefixed but not a login command — not ours.
		return nil, nil
	}
}

// OfferLogin renders the onboarding message shown when the agent reports
// that no usable provider is connected (an "Authentication required"
// prompt error). It lists the loginable providers using the Poe-safe
// DisplaySigil. Safe for concurrent use. Returned text is empty-safe:
// it always yields actionable guidance, even with no OAuth methods.
func (b *Broker) OfferLogin() string {
	loginable := filterLoginable(b.a.AuthMethods())
	if len(loginable) == 0 {
		return "⚠️ This bot has no LLM provider connected, and the agent " +
			"advertises no interactive login methods. Set a provider API key " +
			"in the agent's environment (e.g. `ANTHROPIC_API_KEY`) and restart."
	}
	var sb strings.Builder
	sb.WriteString("⚠️ No LLM provider is connected yet, so I can't answer. " +
		"Connect one by sending one of these (the leading `" + DisplaySigil +
		"` matters — Poe swallows a leading `/`):\n\n")
	for _, m := range loginable {
		shortID := strings.TrimPrefix(m.ID, "oauth-")
		fmt.Fprintf(&sb, "- `%slogin %s` — %s\n", DisplaySigil, shortID, m.Name)
	}
	sb.WriteString("\nThen open the URL I reply with, authenticate, and paste " +
		"the code or redirect URL back here to finish.")
	return sb.String()
}

// help lists the relay commands the broker understands.
func (b *Broker) help() *Outcome {
	s := DisplaySigil
	var sb strings.Builder
	sb.WriteString("Available commands:\n\n")
	for _, c := range brokerCommands {
		if c.avail(b) {
			sb.WriteString("- " + c.Usage() + " — " + c.Help + "\n")
		}
	}
	for _, l := range b.extraHelp {
		sb.WriteString(l)
	}
	if pt := b.passthroughCommands(); len(pt) > 0 {
		sb.WriteString("\nAgent commands:\n\n")
		for _, c := range pt {
			fmt.Fprintf(&sb, "- `%s%s`", s, c.Name)
			if c.Description != "" {
				fmt.Fprintf(&sb, " — %s", c.Description)
			}
			sb.WriteString("\n")
		}
	}
	return &Outcome{Text: sb.String()}
}

// status is the chat front end onto the Status action. Every session
// command in this file is this thin: the implementation lives in
// actions.go so the MCP front end (acp-kit/relaytool) runs the same
// code, and the only thing that differs is how the answer is delivered.
func (b *Broker) status(ctx context.Context, convID string) *Outcome {
	return textOr(b.StatusContext(ctx, convID))
}

// modelsListCap bounds how many models a model listing prints in one
// message.
const modelsListCap = 40

// models lists available model ids, optionally filtered by substring.
// It backs bare `!model`, `!model <filter>` and the undocumented
// `!models [filter]` alias.
func (b *Broker) models(filter string) *Outcome {
	return textOr(b.ModelList(filter))
}

// textOr renders an action's (text, error) as an Outcome, turning the
// no-Controller error into the prose users have always seen.
func textOr(text string, err error) *Outcome {
	if err != nil {
		return &Outcome{Text: capitalise(err.Error()) + "."}
	}
	return &Outcome{Text: text}
}

// capitalise upper-cases the first byte of an error string so it reads
// as a sentence in chat. Error strings are lower-case by Go convention
// and ASCII by ours, so a byte is the right unit.
func capitalise(s string) string {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return s
	}
	return string(s[0]-'a'+'A') + s[1:]
}

// model implements `!model [filter|id]`:
//
//	no arg          → list every available model
//	arg == model id → switch this chat to it
//	anything else   → treat the arg as a list filter
//
// The arg goes through ResolveModel: an exact id switches; a fuzzy query
// with exactly one best candidate switches too, and the reply echoes
// the full id so an approximate match is never silent; anything else
// lists what the filter matches. A selector ("anthropic/claude-opus-*",
// see LatestModel) makes the chat follow the newest model it matches.
func (b *Broker) model(convID, arg string) *Outcome {
	if b.ctrl == nil {
		return &Outcome{Text: "Session control is unavailable."}
	}
	if arg == "" {
		return b.models("")
	}
	all, _ := b.ctrl.AvailableModels()
	if IsSelector(arg) {
		id, err := SelectModelID(all, arg)
		if err != nil {
			return &Outcome{Text: fmt.Sprintf("❌ %v. Use `%smodel` to see available ids.", err, DisplaySigil)}
		}
		if err := b.SelectModel(convID, arg); err != nil {
			return &Outcome{Text: fmt.Sprintf("❌ %v.", err)}
		}
		return &Outcome{Text: fmt.Sprintf("✅ This chat follows `%s` — now `%s`, and a newer model when one ships. Applies from your next message.", arg, id)}
	}
	exact, cands := ResolveModel(all, arg)
	if exact {
		return b.setModel(convID, arg)
	}
	if len(cands) == 1 {
		return b.setModelVia(convID, arg, cands[0].ID)
	}
	return b.models(arg)
}

// setModelVia is setModel for an id that arg resolved to; the reply
// shows both, so an approximate choice is never silent.
func (b *Broker) setModelVia(convID, arg, id string) *Outcome {
	o := b.setModel(convID, id)
	o.Text = fmt.Sprintf("`%s` → `%s`\n", arg, id) + o.Text
	return o
}

// setModel switches the sticky model for the conversation.
func (b *Broker) setModel(convID, id string) *Outcome {
	if err := b.SelectModel(convID, id); err != nil {
		return &Outcome{Text: fmt.Sprintf("❌ %v. Use `%smodel` to see available ids.", err, DisplaySigil)}
	}
	return &Outcome{Text: fmt.Sprintf("✅ Model set to `%s` for this chat — applies from your next message.", id)}
}

// reset drops the conversation's live session so the next turn is fresh.
func (b *Broker) reset(convID string) *Outcome {
	if err := b.NewSession(convID); err != nil {
		return &Outcome{Text: fmt.Sprintf("Couldn't reset: %v.", err)}
	}
	return &Outcome{Text: "🧹 Fresh session — previous context cleared. Your model choice is kept."}
}

// schedules lists what is armed for the conversation.
func (b *Broker) schedules(convID string) *Outcome {
	items, err := b.ScheduleList(convID)
	if err != nil {
		return &Outcome{Text: capitalise(err.Error()) + "."}
	}
	return &Outcome{Text: RenderSchedules(items)}
}

// unschedule disarms one of the conversation's schedules.
func (b *Broker) unschedule(convID, id string) *Outcome {
	if err := b.Unschedule(convID, id); err != nil {
		return &Outcome{Text: fmt.Sprintf("❌ %v.", err)}
	}
	return &Outcome{Text: fmt.Sprintf("🗑️ Cancelled `%s`.", id)}
}

// stop interrupts the turn currently running for the conversation.
//
// Unreachable unless the Controller implements TurnStopper, because
// IsCommand refuses to classify `!stop` as a command otherwise and
// Handle is only reached for recognised commands.
func (b *Broker) stop(ctx context.Context, convID string) *Outcome {
	ts, ok := b.stopper()
	if !ok {
		return &Outcome{Text: "Session control is unavailable."}
	}
	var stopped bool
	if cs, ok := ts.(ContextTurnStopper); ok {
		stopped = cs.StopTurnContext(ctx, convID)
	} else {
		stopped = ts.StopTurn(convID)
	}
	if !stopped {
		return &Outcome{Text: "Nothing is running here."}
	}
	return &Outcome{Text: "🛑 Interrupted."}
}

// list renders the available login methods.
func (b *Broker) list() *Outcome {
	methods := b.a.AuthMethods()
	loginable := filterLoginable(methods)
	if len(loginable) == 0 {
		return &Outcome{Text: "No OAuth login methods available."}
	}
	var sb strings.Builder
	sb.WriteString("Available login methods:\n\n")
	for _, m := range loginable {
		shortID := strings.TrimPrefix(m.ID, "oauth-")
		fmt.Fprintf(&sb, "- `%slogin %s` — %s", DisplaySigil, shortID, m.Name)
		if m.Description != "" {
			fmt.Fprintf(&sb, " (%s)", m.Description)
		}
		sb.WriteString("\n")
	}
	return &Outcome{Text: sb.String()}
}

// start initiates a login.
func (b *Broker) start(ctx context.Context, convID, provider string) (*Outcome, error) {
	methodID, err := b.resolveMethodID(provider)
	if err != nil {
		return &Outcome{Text: err.Error()}, nil
	}

	// Refuse a second concurrent login for this conv.
	b.mu.Lock()
	if existing, ok := b.pending[convID]; ok {
		b.mu.Unlock()
		return &Outcome{Text: alreadyPending(existing)}, nil
	}
	b.mu.Unlock()

	res, err := b.a.Authenticate(ctx, methodID, "", "", false)
	if err != nil {
		return nil, fmt.Errorf("authenticate %s: %w", methodID, err)
	}
	switch res.State {
	case "needs_redirect":
		if res.ID == "" {
			// Agent supports the protocol but didn't return an id —
			// fall back to single-pending-per-method semantics by
			// passing "" on call 2. This still works against older
			// fir builds.
		}
		e := pendingEntry{methodID: methodID, authID: res.ID}
		b.mu.Lock()
		b.pending[convID] = e
		b.mu.Unlock()
		b.watchLogin(convID, e)
		var text string
		if res.Instructions != "" {
			text = fmt.Sprintf("Open this URL to sign in:\n\n%s\n\n%s\n", res.URL, res.Instructions)
		} else {
			text = fmt.Sprintf("Open this URL to authenticate, then paste the URL of the page you land on (even if it fails to load):\n\n%s\n", res.URL)
		}
		return &Outcome{Text: text, URL: res.URL, Instructions: res.Instructions}, nil
	case "ok", "":
		return &Outcome{Text: fmt.Sprintf("✅ Already authenticated (%s).", methodID)}, nil
	case "cancelled":
		return &Outcome{Text: "Login cancelled."}, nil
	default:
		return &Outcome{Text: fmt.Sprintf("Login returned unexpected state: %q.", res.State)}, nil
	}
}

// complete submits the pasted redirect URL.
func (b *Broker) complete(ctx context.Context, convID string, entry pendingEntry, redirect string) (*Outcome, error) {
	if redirect == "" {
		return &Outcome{Text: fmt.Sprintf("Empty paste — send the code or redirect URL, or `%s`.", entry.cancelHint())}, nil
	}
	// Claim the entry before calling the agent: a failed paste means the
	// user must start over (matches the TUI), and claiming first keeps the
	// background waiter from also announcing this login's result.
	if !b.claim(convID, entry) {
		// The background waiter just finished and announced this login;
		// the text is ordinary chat now.
		return nil, nil
	}
	res, err := b.authenticate(ctx, entry, redirect, false)
	return loginOutcome(entry, res, err), nil
}

// loginOutcome renders the result of a paste the agent accepted.
func loginOutcome(entry pendingEntry, res client.AuthResult, err error) *Outcome {
	if err != nil {
		return &Outcome{Text: fmt.Sprintf("❌ Login failed: %v\n\nSend `%s` to try again.", err, entry.retryHint())}
	}
	switch res.State {
	case "ok", "":
		if entry.mcpServer != "" {
			return &Outcome{Text: mcpAuthorised(entry.mcpServer)}
		}
		return &Outcome{Text: fmt.Sprintf("✅ Authenticated (%s).", entry.methodID)}
	case "cancelled":
		return &Outcome{Text: "Login cancelled."}
	default:
		return &Outcome{Text: fmt.Sprintf("Login returned unexpected state: %q.", res.State)}
	}
}

// cancel cancels an in-flight login.
func (b *Broker) cancel(ctx context.Context, convID string, entry pendingEntry) (*Outcome, error) {
	if !b.claim(convID, entry) {
		return &Outcome{Text: "That login already finished."}, nil
	}
	if _, err := b.authenticate(ctx, entry, "", true); err != nil {
		return &Outcome{Text: fmt.Sprintf("Login cancelled (agent reported: %v).", err)}, nil
	}
	return &Outcome{Text: "Login cancelled."}, nil
}

// peek returns the pending entry for convID.
func (b *Broker) peek(convID string) (pendingEntry, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.pending[convID]
	return e, ok
}

// resolveMethodID maps a user-typed provider name to the full method id
// advertised by the agent. Accepts both the short form ("anthropic") and
// the full form ("oauth-anthropic"). Case-insensitive on the short form.
func (b *Broker) resolveMethodID(provider string) (string, error) {
	methods := b.a.AuthMethods()
	loginable := filterLoginable(methods)
	if len(loginable) == 0 {
		return "", errors.New("the agent advertises no OAuth login methods")
	}
	want := strings.ToLower(strings.TrimSpace(provider))
	for _, m := range loginable {
		if m.ID == provider {
			return m.ID, nil
		}
		if strings.EqualFold(strings.TrimPrefix(m.ID, "oauth-"), want) {
			return m.ID, nil
		}
	}
	// Short alias: a unique case-insensitive prefix of a provider name
	// (`!login anth` → anthropic). An ambiguous prefix never guesses.
	var hits []string
	var hitID string
	if want != "" {
		for _, m := range loginable {
			name := strings.TrimPrefix(m.ID, "oauth-")
			if strings.HasPrefix(strings.ToLower(name), want) {
				hits = append(hits, name)
				hitID = m.ID
			}
		}
	}
	if len(hits) == 1 {
		return hitID, nil
	}
	if len(hits) > 1 {
		sort.Strings(hits)
		return "", fmt.Errorf("ambiguous provider %q. Matches: %s", provider, strings.Join(hits, ", "))
	}
	available := make([]string, 0, len(loginable))
	for _, m := range loginable {
		available = append(available, strings.TrimPrefix(m.ID, "oauth-"))
	}
	sort.Strings(available)
	return "", fmt.Errorf("unknown provider %q. Available: %s", provider, strings.Join(available, ", "))
}

// filterLoginable returns only OAuth/agent-typed methods we can actually
// drive over Poe (env_var and terminal methods aren't usable here).
func filterLoginable(methods []client.AuthMethod) []client.AuthMethod {
	out := methods[:0:0]
	for _, m := range methods {
		// type=="" defaults to "agent" per the RFD.
		if m.Type == "" || m.Type == "agent" {
			out = append(out, m)
		}
	}
	return out
}
