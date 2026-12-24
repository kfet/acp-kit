// Package client wraps acp-go-sdk's low-level Connection for ACP relays. It
// manages a single stdio child agent process (e.g. fir --mode acp) and
// dispatches inbound server-initiated ACP calls — session updates, permission
// requests, fs reads/writes — back to the relay.
//
// One AgentProc runs one ACP child process. It can serve many sessions
// concurrently — each NewSession/ResumeSession registers a per-session
// sink that receives the stream of session/update notifications.
//
// The client talks to acp.Connection directly (rather than
// acp.ClientSideConnection) so it can issue the unstable session/list and
// session/resume methods that the SDK doesn't model. Standard methods are
// sent via acp.SendRequest with the SDK's typed request/response structs.
//
// Security: the fs methods (ReadTextFile / WriteTextFile) currently require
// absolute paths but do not sandbox to the session cwd. That is adequate for
// trusted-agent relay deployments; do not expose this client to untrusted
// agents.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/kfet/acp-kit/origin"
)

// SessionUpdateSink receives streaming updates for a single ACP session.
// Each consumer (e.g. a relay) implements this to forward the stream to its
// own transport (SSE, WebSocket, IM channel, ...).
type SessionUpdateSink interface {
	OnUpdate(ctx context.Context, n acp.SessionNotification) error
}

// PermissionPolicy decides how to respond to session/request_permission.
type PermissionPolicy interface {
	Decide(ctx context.Context, req acp.RequestPermissionRequest) acp.RequestPermissionResponse
}

// Caps captures the agent capabilities the relay cares about, parsed
// from the initialize response.
type Caps struct {
	// LoadSession is the standard agentCapabilities.loadSession bool.
	LoadSession bool
	// ListSessions reflects agentCapabilities.sessionCapabilities.list
	// (unstable RFD).
	ListSessions bool
	// ResumeSession reflects agentCapabilities.sessionCapabilities.resume
	// (unstable RFD).
	ResumeSession bool
	// ForkSession reflects agentCapabilities.sessionCapabilities.fork
	// (unstable RFD): the agent implements session/fork.
	ForkSession bool
	// ForkAt reflects agentCapabilities.sessionCapabilities.fork._meta.at:
	// session/fork honours a `_meta.at` entry id choosing the fork point.
	ForkAt bool
	// CloseSession reflects agentCapabilities.sessionCapabilities.close:
	// the agent implements the standard session/close RPC.
	CloseSession bool
	// SessionTitle reflects agentCapabilities.sessionCapabilities.title
	// (an object, `{}` in v1): the agent implements session/set_title.
	// Clients must not call SetTitle without it.
	SessionTitle bool
	// SessionOptions reflects agentCapabilities.sessionCapabilities.options
	// (an object, `{}` in v1): the agent implements session/options and
	// accepts initial configOptions on session setup. Clients must not
	// call SessionOptions without it.
	SessionOptions bool
	// EmbeddedContext reflects
	// agentCapabilities.promptCapabilities.embeddedContext: when true,
	// the relay may emit ContentBlock::Resource (with TextResourceContents)
	// in prompt requests instead of a bare ResourceLink, avoiding an
	// agent-side fetch.
	EmbeddedContext bool
	// Image reflects agentCapabilities.promptCapabilities.image: when
	// true, the relay may include ContentBlock::Image (base64 data plus
	// a mime type) in prompt requests, so an image a human attached
	// reaches the model as an image rather than as a path it has to go
	// and read. False is the ACP default, and the consumer must then
	// fall back to naming the file.
	Image bool
	// Audio reflects agentCapabilities.promptCapabilities.audio, the
	// same deal as Image for ContentBlock::Audio.
	Audio bool
	// SystemPrompt is true when the agent accepts a client system prompt
	// by either path: the stable ACP capability
	// agentCapabilities.sessionCapabilities.systemPrompt, or the
	// deprecated acp-kit extension agentCapabilities._meta
	// ["session.systemPrompt"]. When true the consumer passes the prompt
	// as blocks to NewSession (and ResumeSessionWithSystemPrompt) and the
	// kit picks the wire form; SystemPromptVia says which. When false the
	// consumer must fall back to inlining the same content on first
	// prompt (and re-arm on resume).
	SystemPrompt bool
	// SystemPromptVia names the path SystemPrompt was detected by. The
	// stable capability wins when an agent advertises both.
	SystemPromptVia SystemPromptVia
	// SystemPromptOverride reflects
	// sessionCapabilities.systemPrompt.mode.override: the agent would let
	// a client prompt replace its default instructions. acp-kit itself
	// always sends mode "append".
	SystemPromptOverride bool
	// Extensions captures arbitrary entries from agentCapabilities._meta
	// other than the kit-owned "session.systemPrompt". Consumers can
	// probe for custom extension ids (e.g. "dev.acp-kit.status-line/v1")
	// to discover advertised support. Values are the raw JSON bytes of
	// the entry — typically `{}` or `{"version": N}`. nil when the
	// agent advertised no _meta.
	Extensions map[string]json.RawMessage
	// Notices reflects whether the agent advertised the acp-kit notice
	// extension (see NoticeMethod). Receiving notices does not depend on
	// this — dispatch routes them regardless — but a relay can use it to
	// tell "this agent will tell me about provider retries" from "this
	// agent will simply go quiet".
	Notices bool
	// AuthWait reflects agentCapabilities._meta.auth.wait: the agent
	// supports _meta.auth.wait (see WaitAuth). Without it a relay must
	// not send a wait.
	AuthWait bool
	// AuthClassify reflects agentCapabilities._meta.auth.classify: the
	// agent decides whether a message sent during a login is a paste
	// (see ClassifyAuth).
	AuthClassify bool
	// AuthStatus reflects agentCapabilities.auth.status: the agent
	// answers auth/status and sends auth/status_update (see AuthStatus).
	AuthStatus bool
	// Logout reflects agentCapabilities.auth.logout: the agent
	// implements the standard logout method (see Logout).
	Logout bool
}

// SessionInfo is one entry from a session/list response.
type SessionInfo struct {
	SessionId string  `json:"sessionId"`
	Cwd       string  `json:"cwd,omitempty"`
	Title     *string `json:"title,omitempty"`
	UpdatedAt string  `json:"updatedAt,omitempty"`
}

// listSessionsRequest mirrors the unstable RFD for session/list.
type listSessionsRequest struct {
	Cwd string `json:"cwd,omitempty"`
}

type listSessionsResponse struct {
	Sessions []SessionInfo `json:"sessions"`
}

// Config configures an AgentProc.
type Config struct {
	// Command is the argv used to spawn the agent (e.g. []string{"fir", "--mode", "acp"}).
	Command []string
	// Cwd is the working directory for the child process.
	Cwd string
	// MCPServersForSession, when set, returns the MCP servers to include
	// in session/new and session/resume for a session at the given cwd.
	// This lets a client hand the agent client-hosted MCP servers (e.g. a
	// per-session stdio tool server) without changing the NewSession
	// signature. Nil (the default) means no MCP servers — identical to the
	// previous hardcoded empty list.
	MCPServersForSession func(cwd string) []acp.McpServer
	// Env is the environment for the child. If nil, os.Environ() is used.
	//
	// SECURITY: this env, or the inherited os.Environ() when Env is nil, is
	// handed verbatim to a process that a chat relay drives with text from
	// people who are not the operator. Any credential the child can read it
	// can use — to impersonate the relay, read its history, or re-scope its
	// reach — and no prompt-level guard can take that back. If the relay's
	// own inbound secret leaks into the child's environment, declare it in
	// SecretEnvNames (by variable name) or Secrets (by literal value) so it
	// is dropped before the child ever starts. The child still legitimately
	// needs provider credentials it is meant to use (e.g. ANTHROPIC_API_KEY,
	// POE_API_KEY); scrub only the relay's own secrets, not those.
	Env []string
	// SecretEnvNames are environment variable names dropped from the child's
	// environment before it is spawned — in BOTH the Env-provided and the
	// nil-Env (inherit os.Environ()) paths.
	SecretEnvNames []string
	// Secrets are literal secret VALUES; any variable whose value matches one
	// is dropped whatever it is named. Empty strings are ignored (a
	// config-file deployment legitimately has no token in the environment).
	Secrets []string
	// Policy decides permission responses. If nil, AllowAllPermissions is used.
	Policy PermissionPolicy
	// CloseGrace is how long Close waits after SIGINT before SIGKILL. Default 2s.
	CloseGrace time.Duration
	// Stderr is where the child's stderr is forwarded. If nil, os.Stderr.
	Stderr io.Writer
	// ClientMeta carries extra entries to merge into the outgoing
	// clientCapabilities._meta map at Initialize. Use this to advertise
	// support for custom ACP extensions (keyed by extension id, e.g.
	// "dev.acp-kit.status-line/v1"). Keys collide last-wins with
	// kit-owned entries (e.g. "session.systemPrompt"); pick distinct
	// extension ids to avoid clobber.
	ClientMeta map[string]any

	// NoRespawn disables supervision. By default an agent that exits
	// unexpectedly is logged (exit status plus the tail of its stderr)
	// and re-spawned with capped exponential backoff; sessions the relay
	// holds are re-established on their next use. With NoRespawn the
	// first exit is final: Done closes and every later call fails.
	NoRespawn bool
	// RespawnMin / RespawnMax bound the respawn backoff (defaults 1s and
	// 60s); the delay doubles per consecutive failure. RespawnHealthy is
	// how long a child must have run for the backoff to reset (default
	// 60s).
	RespawnMin, RespawnMax, RespawnHealthy time.Duration
	// Logger receives supervision events (exit, respawn, session
	// recovery). Nil means slog.Default().
	Logger *slog.Logger
	// OnAuthStatus, when set, is called with every auth status the agent
	// reports: the answer to AuthStatus and each auth/status_update
	// notification. Updates are delivered on the connection's read loop,
	// so it must not block.
	OnAuthStatus func(AuthStatus)
}

// AgentProc wraps a single stdio-connected ACP agent process and the ACP
// connection driving it.
type AgentProc struct {
	cfg Config

	// ctx is the context Start was given. Every generation of the child
	// is spawned under it, so cancelling it ends supervision too.
	ctx context.Context
	// respawn is true when this AgentProc owns a real child it may
	// re-spawn after an unexpected exit (Start without NoRespawn).
	respawn bool

	// Final liveness. done is closed exactly once (finish) when the
	// AgentProc is permanently gone: Close, the Start ctx ending, or —
	// with NoRespawn — the first unexpected exit. exitErr holds the
	// result, stored before done is closed. closing is set by Close
	// before it signals the child, so exits can be classified as
	// deliberate; closeCh wakes a supervisor sleeping in backoff.
	done       chan struct{}
	finishOnce sync.Once
	exitErr    atomic.Pointer[error]
	closing    atomic.Bool
	closeCh    chan struct{}
	closeOnce  sync.Once
	restarts   atomic.Int64

	// backoff is the current respawn delay. Only the (single, serial)
	// supervisor goroutine touches it.
	backoff time.Duration

	mu     sync.Mutex
	cur    *gen          // current child generation (never nil after connect)
	genCh  chan struct{} // closed and replaced whenever cur is replaced
	genSeq uint64        // generation counter
	caps   Caps
	// sess records every session the relay opened, keyed by the id the
	// relay holds, so it can be re-established on a fresh child. alias
	// maps a replacement wire id (session/new fallback) back to it;
	// muted holds wire ids whose updates are a session/load replay.
	sess   map[acp.SessionId]*sessRec
	alias  map[acp.SessionId]acp.SessionId
	muted  map[acp.SessionId]bool
	sinks  map[acp.SessionId]SessionUpdateSink // active session sinks
	models *modelState                         // cached model list (nil until first NewSession or Probe)
	// curModel is each session's current model id, keyed by the id the
	// relay holds. models.current is process-wide and names whichever
	// session was opened last; this is per session. See CurrentModel.
	curModel map[acp.SessionId]string

	authMethods []AuthMethod // parsed from initialize response
	authStatus  *AuthStatus  // last auth/status answer or update; nil until one arrives
	agentInfo   AgentInfo    // parsed from initialize response

	// stats holds what the agent reported per session: thinking
	// level and usage. See SessionStats.
	stats map[acp.SessionId]SessionStats
	// titles holds each session's title as last reported by the agent
	// (session_info_update) or stored by a successful SetTitle.
	titles map[acp.SessionId]string

	// availableCommands is the latest agent-advertised command catalog,
	// snapshotted from session/update notifications. Nil until the agent
	// sends an availableCommandsUpdate.
	availableCommands []CommandInfo
}

// hasSecrets reports whether any secret is actually declared — a name in
// SecretEnvNames, or a non-empty literal value in Secrets. Empty value
// strings are ignored, so a config-file deployment that carries no token in
// its environment reads as "nothing to scrub".
func (c Config) hasSecrets() bool {
	if len(c.SecretEnvNames) > 0 {
		return true
	}
	for _, s := range c.Secrets {
		if s != "" {
			return true
		}
	}
	return false
}

// scrubbedEnv returns the environment to hand the child, with the relay's own
// secrets removed. It is the single decision point for cmd.Env in Start, and
// it closes the nil-Env footgun:
//
//   - No secrets declared → pure passthrough. Config.Env is returned as-is,
//     so a nil Env stays nil and Start inherits os.Environ() exactly as
//     before (backwards compatible).
//   - Secrets declared, Env non-nil → the provided slice is scrubbed.
//   - Secrets declared, Env nil → "inherit everything" would otherwise hand
//     the child the full environment INCLUDING the secrets, making the scrub
//     a silent no-op in exactly the case that matters most. So os.Environ()
//     is materialised, scrubbed, and returned explicitly.
//
// The result is never nil when secrets are declared (same reason: a nil
// cmd.Env inherits the parent environment). The caller's Env slice is never
// mutated — a fresh slice is always built.
func (c Config) scrubbedEnv() []string {
	if !c.hasSecrets() {
		return c.Env
	}
	env := c.Env
	if env == nil {
		env = os.Environ()
	}
	return scrubEnv(env, c.SecretEnvNames, c.Secrets)
}

// scrubEnv returns a fresh (never nil) copy of the KEY=VALUE slice env with
// every entry whose name is in names, or whose value literally equals a
// non-empty entry in secrets, removed. env is not mutated.
func scrubEnv(env, names, secrets []string) []string {
	dropName := make(map[string]struct{}, len(names))
	for _, n := range names {
		dropName[n] = struct{}{}
	}
	dropVal := make(map[string]struct{}, len(secrets))
	for _, s := range secrets {
		if s == "" {
			continue
		}
		dropVal[s] = struct{}{}
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, val, _ := strings.Cut(kv, "=")
		if _, ok := dropName[name]; ok {
			continue
		}
		if _, ok := dropVal[val]; ok {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// mcpFor returns the configured MCP servers for a session cwd, or an
// empty (non-nil) slice when no hook is set.
func (c Config) mcpFor(cwd string) []acp.McpServer {
	if c.MCPServersForSession == nil {
		return []acp.McpServer{}
	}
	if s := c.MCPServersForSession(cwd); s != nil {
		return s
	}
	return []acp.McpServer{}
}

// parseAuthMethods extracts the authMethods array from a raw initialize
// response. Reads only the fields the relay actually uses; extra _meta
// is ignored.
func parseAuthMethods(raw json.RawMessage) []AuthMethod {
	var env struct {
		AuthMethods []AuthMethod `json:"authMethods"`
	}
	_ = json.Unmarshal(raw, &env)
	return env.AuthMethods
}

// parseCaps extracts agentCapabilities.{loadSession,sessionCapabilities.{list,resume}}
// from a raw initialize response. Missing fields default to false.
func parseCaps(raw json.RawMessage) Caps {
	var env struct {
		AgentCapabilities struct {
			LoadSession         bool `json:"loadSession"`
			SessionCapabilities struct {
				List    *json.RawMessage `json:"list"`
				Resume  *json.RawMessage `json:"resume"`
				Close   *json.RawMessage `json:"close"`
				Title   json.RawMessage  `json:"title"`
				Options json.RawMessage  `json:"options"`
				Fork    *struct {
					Meta map[string]json.RawMessage `json:"_meta"`
				} `json:"fork"`
			} `json:"sessionCapabilities"`
			PromptCapabilities struct {
				EmbeddedContext bool `json:"embeddedContext"`
				Image           bool `json:"image"`
				Audio           bool `json:"audio"`
			} `json:"promptCapabilities"`
			Auth struct {
				Status json.RawMessage `json:"status"`
				Logout json.RawMessage `json:"logout"`
			} `json:"auth"`
			Meta map[string]json.RawMessage `json:"_meta"`
		} `json:"agentCapabilities"`
	}
	_ = json.Unmarshal(raw, &env)
	fork := env.AgentCapabilities.SessionCapabilities.Fork
	stable, override := parseSystemPromptCap(raw)
	_, legacy := env.AgentCapabilities.Meta[legacySystemPromptKey]
	via := SystemPromptNone
	switch {
	case stable:
		via = SystemPromptStable
	case legacy:
		via = SystemPromptLegacyMeta
	}
	var exts map[string]json.RawMessage
	if len(env.AgentCapabilities.Meta) > 0 {
		exts = make(map[string]json.RawMessage, len(env.AgentCapabilities.Meta))
		for k, v := range env.AgentCapabilities.Meta {
			if k == legacySystemPromptKey {
				continue
			}
			exts[k] = v
		}
		if len(exts) == 0 {
			exts = nil
		}
	}
	authCap := parseAuthCap(exts)
	return Caps{
		LoadSession:          env.AgentCapabilities.LoadSession,
		ListSessions:         env.AgentCapabilities.SessionCapabilities.List != nil,
		ResumeSession:        env.AgentCapabilities.SessionCapabilities.Resume != nil,
		ForkSession:          fork != nil,
		ForkAt:               fork != nil && fork.Meta["at"] != nil,
		CloseSession:         env.AgentCapabilities.SessionCapabilities.Close != nil,
		SessionTitle:         isJSONObject(env.AgentCapabilities.SessionCapabilities.Title),
		SessionOptions:       isJSONObject(env.AgentCapabilities.SessionCapabilities.Options),
		EmbeddedContext:      env.AgentCapabilities.PromptCapabilities.EmbeddedContext,
		Image:                env.AgentCapabilities.PromptCapabilities.Image,
		Audio:                env.AgentCapabilities.PromptCapabilities.Audio,
		SystemPrompt:         via != SystemPromptNone,
		SystemPromptVia:      via,
		SystemPromptOverride: override,
		Extensions:           exts,
		Notices:              parseNoticeCap(exts),
		AuthWait:             authCap.Wait,
		AuthClassify:         authCap.Classify,
		AuthStatus:           isJSONObject(env.AgentCapabilities.Auth.Status),
		Logout:               isJSONObject(env.AgentCapabilities.Auth.Logout),
	}
}

// Caps returns the agent's advertised capabilities (parsed at Initialize).
// It is refreshed each time the agent is re-spawned.
func (a *AgentProc) Caps() Caps {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.caps
}

// NewSession creates a new ACP session and wires the given sink to receive
// its updates. Returns the ACP session id.
//
// systemPromptBlocks, when non-nil, is the session's system prompt. With
// the stable ACP capability (Caps().SystemPromptVia == SystemPromptStable)
// it is sent as params.systemPrompt {mode: "append", content: blocks} and
// re-sent whenever the kit re-establishes the session (resume, load, fork,
// respawn recovery). Otherwise it goes in the deprecated
// _meta["session.systemPrompt"].blocks, as before the stable capability.
// Callers should only pass it when Caps().SystemPrompt is true, and only
// text blocks: the stable spec forbids other block types for now.
func (a *AgentProc) NewSession(ctx context.Context, cwd string, sink SessionUpdateSink, systemPromptBlocks []acp.ContentBlock) (acp.SessionId, error) {
	return a.NewSessionWithMeta(ctx, cwd, sink, systemPromptBlocks, nil)
}

// NewSessionWithMeta is NewSession plus caller-supplied `_meta` entries on
// the session/new request. Relays use it to pass create-time placement or
// routing hints an agent understands (e.g. a `host` entry telling a
// tmux-multiplexing agent which SSH host to run the session's pane on).
//
// extraMeta is merged into the request's `_meta`. On the deprecated
// legacy path the reserved "session.systemPrompt" key is owned by
// systemPromptBlocks and overwrites any same-named entry. An empty/nil
// extraMeta with no legacy system prompt leaves `_meta` absent from the
// wire entirely, exactly as NewSession does.
func (a *AgentProc) NewSessionWithMeta(ctx context.Context, cwd string, sink SessionUpdateSink, systemPromptBlocks []acp.ContentBlock, extraMeta map[string]any) (acp.SessionId, error) {
	var base map[string]any
	if len(extraMeta) > 0 {
		base = make(map[string]any, len(extraMeta))
		for k, v := range extraMeta {
			base[k] = v
		}
	}
	base = withOrigin(ctx, base)
	g, err := a.live(ctx)
	if err != nil {
		return "", err
	}
	caps := a.Caps()
	req := acp.NewSessionRequest{
		Cwd:           cwd,
		McpServers:    a.cfg.mcpFor(cwd),
		Meta:          mustMeta(withLegacySystemPrompt(caps, base, systemPromptBlocks)),
		SystemPrompt:  stableSystemPrompt(caps, systemPromptBlocks),
		ConfigOptions: initialConfig(ctx, caps),
	}
	resp, err := rpc[sessionResponse](ctx, g, acp.AgentMethodSessionNew, req)
	if err != nil {
		return "", err
	}
	a.track(resp.SessionId, cwd, base, systemPromptBlocks, g)
	a.mu.Lock()
	a.sinks[resp.SessionId] = sink
	a.noteConfig(resp.SessionId, resp.ConfigOptions)
	a.noteModels(resp.SessionId, resp.modelState())
	a.mu.Unlock()
	return resp.SessionId, nil
}

// SetModel selects the session's model. New-style agents (ACP >= 0.13) are
// driven through session/set_config_option using the id of the "model"
// config option; older agents through the session/set_model RPC.
func (a *AgentProc) SetModel(ctx context.Context, sid acp.SessionId, modelID string) error {
	a.mu.Lock()
	configID := ""
	if a.models != nil {
		configID = a.models.configID
	}
	a.mu.Unlock()
	var err error
	if configID != "" {
		err = a.SetConfigOption(ctx, sid, configID, modelID)
	} else {
		err = a.setModelLegacy(ctx, sid, modelID)
	}
	if err != nil {
		return err
	}
	a.mu.Lock()
	if _, ok := a.sinks[sid]; ok {
		a.curModel[sid] = modelID
	}
	a.mu.Unlock()
	return nil
}

func (a *AgentProc) setModelLegacy(ctx context.Context, sid acp.SessionId, modelID string) error {
	g, wire, err := a.route(ctx, sid)
	if err != nil {
		return err
	}
	_, err = rpc[json.RawMessage](ctx, g, agentMethodSessionSetModel, setSessionModelRequest{
		SessionId: wire,
		ModelId:   modelID,
	})
	return err
}

// noteModels records a session response's model state: the
// process-wide list Models() serves, and sid's own current model.
// a.mu held. A nil ms is a no-op.
func (a *AgentProc) noteModels(sid acp.SessionId, ms *modelState) {
	if ms == nil {
		return
	}
	a.models = ms
	if ms.current != "" {
		a.curModel[sid] = ms.current
	}
}

// CurrentModel returns the model id session sid is running, as last
// reported by the agent for that session (session/new, session/resume,
// respawn re-establishment, a config option update) or set by a
// successful SetModel. sid is the id the relay holds, not a respawn
// wire alias. ok is false when the session's model is unknown; callers
// may then fall back to the process-wide current from Models().
func (a *AgentProc) CurrentModel(sid acp.SessionId) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	m, ok := a.curModel[sid]
	return m, ok
}

// setSessionConfigOptionRequest is the params for session/set_config_option.
// It is wire-identical to the SDK's SetSessionConfigOptionValueId variant,
// and is what older (pre-0.13) agents such as fir already accept.
type setSessionConfigOptionRequest struct {
	SessionId acp.SessionId `json:"sessionId"`
	ConfigId  string        `json:"configId"`
	Value     string        `json:"value"`
}

// SetConfigOption calls the session/set_config_option RPC. Used for the
// model selector on new-style agents, and for thinking_level and similar
// dropdown-style knobs.
func (a *AgentProc) SetConfigOption(ctx context.Context, sid acp.SessionId, configID, value string) error {
	g, wire, err := a.route(ctx, sid)
	if err != nil {
		return err
	}
	_, err = rpc[json.RawMessage](ctx, g, acp.AgentMethodSessionSetConfigOption, setSessionConfigOptionRequest{
		SessionId: wire,
		ConfigId:  configID,
		Value:     value,
	})
	return err
}

// SessionNotFoundCode is the stable JSON-RPC error code an ACP agent returns
// when a request references a session it no longer holds in memory (released
// or idle-reaped). It is the shared contract between the agent (fir) and
// relays: on this code a relay can drop its cached session and re-create it.
const SessionNotFoundCode = -32001

// releaseSessionRequest is the params for the session/release RPC.
type releaseSessionRequest struct {
	SessionId acp.SessionId `json:"sessionId"`
}

// ReleaseSession asks the agent to tear down and forget an in-memory session,
// freeing its extension/MCP subprocesses. The on-disk session is left intact.
// Returns a *acp.RequestError with code SessionNotFoundCode if the agent does
// not hold the session (see IsSessionNotFound).
func (a *AgentProc) ReleaseSession(ctx context.Context, sid acp.SessionId) error {
	g, wire, err := a.peek(ctx, sid)
	if err != nil {
		return err
	}
	_, err = rpc[json.RawMessage](ctx, g, "session/release", releaseSessionRequest{
		SessionId: wire,
	})
	return err
}

// CloseSession asks the agent to free an in-memory session's resources
// (extension/MCP subprocesses). It uses the standard session/close RPC
// when the agent advertises sessionCapabilities.close, otherwise fir's
// unstable session/release. The on-disk session is left intact.
func (a *AgentProc) CloseSession(ctx context.Context, sid acp.SessionId) error {
	if !a.Caps().CloseSession {
		return a.ReleaseSession(ctx, sid)
	}
	g, wire, err := a.peek(ctx, sid)
	if err != nil {
		return err
	}
	_, err = rpc[json.RawMessage](ctx, g, acp.AgentMethodSessionClose, acp.CloseSessionRequest{
		SessionId: wire,
	})
	return err
}

// IsSessionNotFound reports whether err is the typed ACP session-not-found
// error (JSON-RPC code SessionNotFoundCode). Relays use it to distinguish a
// recoverable "agent forgot this session" condition from other failures.
func IsSessionNotFound(err error) bool {
	if err == nil {
		return false
	}
	var re *acp.RequestError
	if errors.As(err, &re) {
		return re.Code == SessionNotFoundCode
	}
	return false
}

// ModelInfo is one entry in the agent's available-models list.
type ModelInfo struct {
	ID   string // "provider/modelID"
	Name string // human-readable label
}

// CommandInfo is one agent-advertised command (from an
// availableCommandsUpdate session notification).
type CommandInfo struct {
	Name        string // command name, e.g. "reload" (invoked as "/reload")
	Description string
}

// AvailableCommands returns a snapshot of the agent's last-advertised
// command catalog. Empty until the agent sends an availableCommandsUpdate.
// Safe for concurrent use.
func (a *AgentProc) AvailableCommands() []CommandInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]CommandInfo, len(a.availableCommands))
	copy(out, a.availableCommands)
	return out
}

// Models returns a snapshot of the agent's last-seen available models:
// from the newest session setup response, session/options answer or
// config_option_update notification.
// Empty until a session has been created (or ProbeModels has run).
func (a *AgentProc) Models() (models []ModelInfo, currentID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.models == nil {
		return nil, ""
	}
	out := make([]ModelInfo, len(a.models.models))
	copy(out, a.models.models)
	return out, a.models.current
}

// ProbeModels reads the agent's available-models list: through
// session/options when the agent advertises it, else by creating a
// throwaway session in a temp dir and dropping it. The cached snapshot is returned
// from Models() afterwards. Idempotent: a no-op if Models() already has
// a list.
func (a *AgentProc) ProbeModels(ctx context.Context) error {
	ctx = context.WithValue(ctx, configValuesKey{}, nil)
	a.mu.Lock()
	if a.models != nil {
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()

	probeCwd, err := os.MkdirTemp("", "acp-kit-probe-*")
	if err != nil {
		return fmt.Errorf("probe models: %w", err)
	}
	defer os.RemoveAll(probeCwd)

	// session/options answers without creating a session; fall back to a
	// throwaway session when the agent lacks it or the answer has no model.
	if a.Caps().SessionOptions {
		if _, err := a.SessionOptions(ctx, probeCwd, ""); err == nil {
			a.mu.Lock()
			probed := a.models != nil
			a.mu.Unlock()
			if probed {
				return nil
			}
		}
	}

	// Use a noop sink — we don't care about updates.
	sid, err := a.NewSession(ctx, probeCwd, noopSink{}, nil)
	if err != nil {
		return fmt.Errorf("probe: new session: %w", err)
	}
	// Drop the sink; the probe session is never prompted so it stays
	// idle in the agent for the AgentProc's lifetime (no session/delete
	// RPC exists). Cost: one map entry on the agent side.
	a.DropSession(sid)
	return nil
}

type noopSink struct{}

func (noopSink) OnUpdate(context.Context, acp.SessionNotification) error { return nil }

// ListSessions calls the unstable session/list. Caller must check Caps().ListSessions first.
func (a *AgentProc) ListSessions(ctx context.Context, cwd string) ([]SessionInfo, error) {
	g, err := a.live(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := rpc[listSessionsResponse](ctx, g, "session/list", listSessionsRequest{Cwd: cwd})
	if err != nil {
		return nil, err
	}
	return resp.Sessions, nil
}

// ResumeSession calls the unstable session/resume and registers the sink
// for the resumed session. Caller must check Caps().ResumeSession first.
// The given sid is the agent-returned identifier (as listed by ListSessions).
// It sends no system prompt; see ResumeSessionWithSystemPrompt.
func (a *AgentProc) ResumeSession(ctx context.Context, cwd string, sid acp.SessionId, sink SessionUpdateSink) error {
	return a.ResumeSessionWithSystemPrompt(ctx, cwd, sid, sink, nil)
}

// ResumeSessionWithSystemPrompt is ResumeSession that also carries the
// session's system prompt. With the stable ACP capability the blocks are
// re-sent as params.systemPrompt, as the spec asks clients to do on every
// lifecycle request. On the deprecated legacy path nothing extra goes on
// the wire (that extension only covered session/new). Either way the
// blocks are remembered for respawn recovery.
func (a *AgentProc) ResumeSessionWithSystemPrompt(ctx context.Context, cwd string, sid acp.SessionId, sink SessionUpdateSink, systemPromptBlocks []acp.ContentBlock) error {
	g, err := a.live(ctx)
	if err != nil {
		return err
	}
	caps := a.Caps()
	resp, err := rpc[sessionResponse](ctx, g, acp.AgentMethodSessionResume, acp.ResumeSessionRequest{
		SessionId:     sid,
		Cwd:           cwd,
		McpServers:    a.cfg.mcpFor(cwd),
		Meta:          mustMeta(withOrigin(ctx, nil)),
		SystemPrompt:  stableSystemPrompt(caps, systemPromptBlocks),
		ConfigOptions: initialConfig(ctx, caps),
	})
	if err != nil {
		return err
	}
	a.track(sid, cwd, withOrigin(ctx, nil), systemPromptBlocks, g)
	a.mu.Lock()
	a.sinks[sid] = sink
	a.noteConfig(sid, resp.ConfigOptions)
	a.noteModels(sid, resp.modelState())
	a.mu.Unlock()
	return nil
}

// ErrForkUnsupported is returned by ForkSession when the agent does not
// advertise sessionCapabilities.fork (or, with a fork point, fork._meta.at).
// Callers should fall back to a fresh session.
var ErrForkUnsupported = errors.New("acp agent: session/fork not supported")

// ForkSession calls the unstable session/fork on parent and registers sink
// for the returned child session exactly as NewSession/ResumeSession do:
// same update routing, and after an agent respawn the child is recovered
// by resuming it. at, when non-empty, is sent as `_meta.at` and names the
// entry to fork at; empty lets the agent choose (fir: the parent's latest
// entry with no tool call left unfinished). The parent's system prompt, if
// the kit knows one, is re-sent with the stable capability and inherited
// by the child. Returns ErrForkUnsupported (wrapped) when the agent does
// not advertise the needed capability.
func (a *AgentProc) ForkSession(ctx context.Context, cwd string, parent acp.SessionId, at string, sink SessionUpdateSink) (acp.SessionId, error) {
	caps := a.Caps()
	if !caps.ForkSession {
		return "", ErrForkUnsupported
	}
	if at != "" && !caps.ForkAt {
		return "", fmt.Errorf("%w: fork point (_meta.at) not advertised", ErrForkUnsupported)
	}
	g, wire, err := a.route(ctx, parent)
	if err != nil {
		return "", err
	}
	sys := a.systemPromptOf(parent)
	var meta map[string]any
	if at != "" {
		meta = map[string]any{"at": at}
	}
	req := acp.UnstableForkSessionRequest{SessionId: wire, Cwd: cwd, McpServers: a.cfg.mcpFor(cwd), SystemPrompt: stableSystemPrompt(caps, sys), Meta: mustMeta(withOrigin(ctx, meta))}
	resp, err := rpc[sessionResponse](ctx, g, acp.AgentMethodSessionFork, req)
	if err != nil {
		return "", err
	}
	if resp.SessionId == "" {
		return "", errors.New("acp agent: session/fork returned no sessionId")
	}
	a.track(resp.SessionId, cwd, withOrigin(ctx, nil), sys, g)
	a.mu.Lock()
	a.sinks[resp.SessionId] = sink
	a.noteConfig(resp.SessionId, resp.ConfigOptions)
	a.noteModels(resp.SessionId, resp.modelState())
	a.mu.Unlock()
	return resp.SessionId, nil
}

// Prompt sends a user message to the session. Returns the stop reason.
// The prompt is a sequence of ACP content blocks; callers build these
// from the latest user text plus any attachments.
//
// If ctx is cancelled, Prompt tells the agent so with a session/cancel
// notification before returning. Abandoning the JSON-RPC request only
// stops the CLIENT waiting: the agent never hears about it and its
// in-flight tool keeps running. That was observed in the wild — a relay
// gave up on a turn and the agent went on writing files for another
// minute — so the notification is sent here, once, rather than left to
// every caller to remember.
//
// Prompt then waits for the agent to answer the cancelled prompt, so
// the caller's next prompt reaches an agent whose run has unwound.
//
// It is best-effort and bounded by cancelNotifyTimeout: a child wedged
// badly enough not to answer is past helping. ctx's error is returned
// regardless.
func (a *AgentProc) Prompt(ctx context.Context, sid acp.SessionId, prompt []acp.ContentBlock) (acp.StopReason, error) {
	res, err := a.PromptTurn(ctx, sid, prompt)
	return res.Stop, err
}

// TurnResult is what one session/prompt round trip reports.
type TurnResult struct {
	// Stop is the stop reason of the turn.
	Stop acp.StopReason
	// LeafID is the agent's id for the last entry of the turn, read from
	// the prompt response's _meta.leafId. It is empty when the agent does
	// not report it. An agent that reports it accepts it as the
	// session/fork _meta.at value (see ForkSession).
	LeafID string
}

// TurnPrompter is a Prompter that also reports the turn's leaf id.
// *AgentProc satisfies it.
type TurnPrompter interface {
	PromptTurn(ctx context.Context, sid acp.SessionId, prompt []acp.ContentBlock) (TurnResult, error)
}

// promptTurn runs one turn through p, and reads the leaf id when p can
// report it.
func promptTurn(ctx context.Context, p Prompter, sid acp.SessionId, prompt []acp.ContentBlock) (TurnResult, error) {
	if tp, ok := p.(TurnPrompter); ok {
		return tp.PromptTurn(ctx, sid, prompt)
	}
	stop, err := p.Prompt(ctx, sid, prompt)
	return TurnResult{Stop: stop}, err
}

// leafIDOf reads _meta.leafId from a prompt response. A missing or
// non-string value gives "".
func leafIDOf(meta acp.Meta) string {
	var s string
	_ = meta.Get("leafId", &s)
	return s
}

// PromptTurn is Prompt, and it also returns the turn's leaf id (see
// TurnResult). The cancellation behaviour is the same as Prompt.
func (a *AgentProc) PromptTurn(ctx context.Context, sid acp.SessionId, prompt []acp.ContentBlock) (TurnResult, error) {
	g, wire, err := a.route(ctx, sid)
	if err != nil {
		return TurnResult{}, err
	}
	// The request runs detached from ctx, so a cancelled ctx does not
	// abandon it: the agent's own answer to the cancelled prompt is what
	// tells us its run has unwound. A caller that sent its next prompt
	// before that answer would reach an agent still busy with the old
	// run.
	type result struct {
		resp acp.PromptResponse
		err  error
	}
	rctx, stopReq := context.WithCancel(context.WithoutCancel(ctx))
	defer stopReq()
	ch := make(chan result, 1)
	go func() {
		resp, err := rpc[acp.PromptResponse](rctx, g, acp.AgentMethodSessionPrompt, acp.PromptRequest{
			SessionId: wire,
			Prompt:    prompt,
			Meta:      mustMeta(withOrigin(ctx, nil)),
		})
		ch <- result{resp, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return TurnResult{}, r.err
		}
		return TurnResult{Stop: r.resp.StopReason, LeafID: leafIDOf(r.resp.Meta)}, nil
	case <-ctx.Done():
	}
	cctx, stop := context.WithTimeout(context.WithoutCancel(ctx), cancelNotifyTimeout)
	defer stop()
	_ = a.Cancel(cctx, sid)
	select {
	case r := <-ch:
		// An agent that died while unwinding must still read as dead,
		// so supervision can tell it from a plain cancel.
		if errors.Is(r.err, ErrAgentDied) {
			return TurnResult{}, r.err
		}
	case <-cctx.Done():
	}
	return TurnResult{}, ctx.Err()
}

// cancelNotifyTimeout bounds the courtesy session/cancel Prompt sends
// after its own context was cancelled, and the wait for the agent to
// answer the cancelled prompt after it. See Prompt.
const cancelNotifyTimeout = 5 * time.Second

// Cancel requests cancellation of an in-flight prompt for a session.
func (a *AgentProc) Cancel(ctx context.Context, sid acp.SessionId) error {
	g, wire, err := a.peek(ctx, sid)
	if err != nil {
		return err
	}
	return g.conn.SendNotification(ctx, acp.AgentMethodSessionCancel, acp.CancelNotification{SessionId: wire})
}

// DropSession removes the sink for a session and forgets it for
// respawn recovery.
func (a *AgentProc) DropSession(sid acp.SessionId) {
	a.mu.Lock()
	a.untrackLocked(sid)
	delete(a.sinks, sid)
	delete(a.stats, sid)
	delete(a.titles, sid)
	delete(a.curModel, sid)
	a.mu.Unlock()
}

// RebindSink replaces the sink for an existing session id.
func (a *AgentProc) RebindSink(sid acp.SessionId, sink SessionUpdateSink) {
	a.mu.Lock()
	a.sinks[sid] = sink
	a.mu.Unlock()
}

// Authenticate invokes the ACP authenticate RPC. Modes:
//
//   - id == "" && redirect == "" && !cancel : start an interactive login.
//     The agent returns a fresh id (and URL) in AuthResult.
//   - id != "" && redirect != ""            : submit the pasted redirect.
//   - id != "" && cancel == true            : cancel that pending login.
//
// methodID must match the id advertised in the initialize response (e.g.
// "oauth-anthropic"). Requires an agent that supports the
// _meta.auth.interactive extension; older agents will run the legacy
// blocking flow and may return an empty AuthResult.
func (a *AgentProc) Authenticate(ctx context.Context, methodID, id, redirect string, cancel bool) (AuthResult, error) {
	return a.AuthenticateSession(ctx, "", methodID, id, redirect, cancel)
}

// AuthenticateSession is Authenticate scoped to one ACP session: a
// non-empty sessionID is sent as _meta.auth.sessionId. Session-scoped
// methods need it — "mcp:<server>" logs in an MCP server, and MCP
// servers live per session. Those ids are dynamic and never advertised
// at initialize, so methodID is sent as given and is NOT checked
// against AuthMethods.
func (a *AgentProc) AuthenticateSession(ctx context.Context, sessionID, methodID, id, redirect string, cancel bool) (AuthResult, error) {
	authMeta := map[string]any{"interactive": true}
	if sessionID != "" {
		authMeta["sessionId"] = sessionID
	}
	if id != "" {
		authMeta["id"] = id
	}
	if redirect != "" {
		authMeta["redirect"] = redirect
	}
	if cancel {
		authMeta["cancel"] = true
	}
	return a.authRPC(ctx, methodID, authMeta)
}

// authRPC sends one authenticate call carrying authMeta as _meta.auth.
func (a *AgentProc) authRPC(ctx context.Context, methodID string, authMeta map[string]any) (AuthResult, error) {
	params := map[string]any{
		"methodId": methodID,
		"_meta":    map[string]any{"auth": authMeta},
	}
	g, err := a.live(ctx)
	if err != nil {
		return AuthResult{}, err
	}
	raw, err := rpc[json.RawMessage](ctx, g, acp.AgentMethodAuthenticate, params)
	if err != nil {
		return AuthResult{}, err
	}
	return parseAuthResult(raw), nil
}

// WaitAuth blocks until the pending interactive login id ends by any
// source — a pasted redirect, the agent's loopback callback, device-code
// polling, a cancel or a timeout — and returns its final state ("ok" or
// "cancelled") or the login's error. It sends _meta.auth.wait and never
// feeds or cancels the flow; cancelling ctx just stops waiting.
//
// An agent without wait support treats the request as a new call 1 and
// answers "needs_redirect" with a fresh id: callers must cancel that id
// and treat waiting as unsupported. sessionID scopes session methods
// ("mcp:<server>") as in AuthenticateSession.
func (a *AgentProc) WaitAuth(ctx context.Context, sessionID, methodID, id string) (AuthResult, error) {
	authMeta := map[string]any{"interactive": true, "id": id, "wait": true}
	if sessionID != "" {
		authMeta["sessionId"] = sessionID
	}
	return a.authRPC(ctx, methodID, authMeta)
}

// SupportsAuthWait reports whether the agent announced _meta.auth.wait.
func (a *AgentProc) SupportsAuthWait() bool { return a.Caps().AuthWait }

// SupportsAuthClassify reports whether the agent announced
// _meta.auth.classify.
func (a *AgentProc) SupportsAuthClassify() bool { return a.Caps().AuthClassify }

// ClassifyAuth sends text to the pending login id as a paste and lets
// the agent decide whether it is one (_meta.auth.classify). Results:
// state "not_a_paste" (login still pending), "unknown_login" (id unknown
// or finished), otherwise the call-2 result ("ok", "cancelled") or the
// login's error. Only send it to an agent that SupportsAuthClassify.
func (a *AgentProc) ClassifyAuth(ctx context.Context, sessionID, methodID, id, text string) (AuthResult, error) {
	authMeta := map[string]any{"interactive": true, "id": id, "redirect": text, "classify": true}
	if sessionID != "" {
		authMeta["sessionId"] = sessionID
	}
	return a.authRPC(ctx, methodID, authMeta)
}

// authCapMeta is agentCapabilities._meta.auth.
type authCapMeta struct {
	Wait     bool `json:"wait"`
	Classify bool `json:"classify"`
}

func parseAuthCap(exts map[string]json.RawMessage) authCapMeta {
	var c authCapMeta
	if raw, ok := exts["auth"]; ok {
		_ = json.Unmarshal(raw, &c)
	}
	return c
}

// parseAuthResult extracts state/id/url/instructions from a raw authenticate
// response. Missing fields → zero values.
func parseAuthResult(raw json.RawMessage) AuthResult {
	var env struct {
		Meta struct {
			Auth struct {
				State        string `json:"state"`
				ID           string `json:"id"`
				URL          string `json:"url"`
				Instructions string `json:"instructions"`
			} `json:"auth"`
		} `json:"_meta"`
	}
	_ = json.Unmarshal(raw, &env)
	return AuthResult{
		State:        env.Meta.Auth.State,
		ID:           env.Meta.Auth.ID,
		URL:          env.Meta.Auth.URL,
		Instructions: env.Meta.Auth.Instructions,
	}
}

// AuthMethods returns the auth methods the agent advertised at Initialize.
// Empty if the agent didn't advertise any (or initialize hasn't run yet).
func (a *AgentProc) AuthMethods() []AuthMethod {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]AuthMethod, len(a.authMethods))
	copy(out, a.authMethods)
	return out
}

// ---- Inbound dispatch (server-initiated calls from the agent) ----

// dispatch routes inbound JSON-RPC requests to the appropriate handler.
// Mirrors the SDK's ClientSideConnection.handle but lives here so we can
// own the underlying Connection.
func (a *AgentProc) dispatch(ctx context.Context, method string, params json.RawMessage) (any, *acp.RequestError) {
	switch method {
	case acp.ClientMethodSessionUpdate:
		var p acp.SessionNotification
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, acp.NewInvalidParams(map[string]any{"error": err.Error()})
		}
		if err := a.sessionUpdate(ctx, p); err != nil {
			return nil, toReqErr(err)
		}
		return nil, nil
	case acp.ClientMethodSessionRequestPermission:
		var p acp.RequestPermissionRequest
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, acp.NewInvalidParams(map[string]any{"error": err.Error()})
		}
		return a.cfg.Policy.Decide(ctx, p), nil
	case acp.ClientMethodFsReadTextFile:
		var p acp.ReadTextFileRequest
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, acp.NewInvalidParams(map[string]any{"error": err.Error()})
		}
		resp, err := a.readTextFile(p)
		if err != nil {
			return nil, toReqErr(err)
		}
		return resp, nil
	case acp.ClientMethodFsWriteTextFile:
		var p acp.WriteTextFileRequest
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, acp.NewInvalidParams(map[string]any{"error": err.Error()})
		}
		if err := a.writeTextFile(p); err != nil {
			return nil, toReqErr(err)
		}
		return acp.WriteTextFileResponse{}, nil
	default:
		// Extension methods ("_"-prefixed) are the sanctioned escape hatch.
		// We recognise auth/status_update and the acp-kit notice; anything else is
		// unknown to us, and the spec says to ignore unrecognized
		// notifications rather than fail them.
		if method == acp.ClientMethodAuthStatusUpdate {
			a.handleAuthStatusUpdate(params)
			return nil, nil
		}
		if method == NoticeMethod {
			a.handleNotice(ctx, params)
			return nil, nil
		}
		if strings.HasPrefix(method, "_") {
			return nil, nil
		}
		// Terminal methods and any unknown call: we never advertised
		// the capability, so the agent shouldn't be calling these.
		return nil, acp.NewMethodNotFound(method)
	}
}

func toReqErr(err error) *acp.RequestError {
	return acp.NewInternalError(map[string]any{"error": err.Error()})
}

func (a *AgentProc) sinkFor(sid acp.SessionId) SessionUpdateSink {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sinks[sid]
}

// sessionUpdate fans out to the per-session sink.
func (a *AgentProc) sessionUpdate(ctx context.Context, params acp.SessionNotification) error {
	// Snapshot the agent's advertised command catalog as it arrives, so
	// AvailableCommands() reflects the latest update regardless of which
	// session carried it. (Commands are a process-global concern in fir
	// and similar agents.)
	if u := params.Update.AvailableCommandsUpdate; u != nil {
		cmds := make([]CommandInfo, 0, len(u.AvailableCommands))
		for _, c := range u.AvailableCommands {
			cmds = append(cmds, CommandInfo{Name: c.Name, Description: c.Description})
		}
		a.mu.Lock()
		a.availableCommands = cmds
		a.mu.Unlock()
	}
	sid, ok := a.callerFor(params.SessionId)
	if !ok {
		return nil // session/load history replay during recovery
	}
	params.SessionId = sid
	if n := params.Update.Notice; n != nil {
		a.deliverNotice(ctx, stableNotice(sid, n))
		return nil
	}
	a.noteUpdate(params.SessionId, params.Update)
	if s := a.sinkFor(params.SessionId); s != nil {
		return s.OnUpdate(ctx, params)
	}
	return nil
}

// readTextFile reads from disk relative to the agent's cwd.
func (a *AgentProc) readTextFile(params acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	if !filepath.IsAbs(params.Path) {
		return acp.ReadTextFileResponse{}, fmt.Errorf("path must be absolute: %s", params.Path)
	}
	b, err := os.ReadFile(params.Path) //nolint:gosec // path is agent-driven within its own cwd
	if err != nil {
		return acp.ReadTextFileResponse{}, err
	}
	content := string(b)
	if params.Line != nil || params.Limit != nil {
		lines := strings.Split(content, "\n")
		start := 0
		if params.Line != nil && *params.Line > 0 {
			start = int(min(*params.Line-1, int64(len(lines))))
		}
		end := len(lines)
		if params.Limit != nil && *params.Limit > 0 && *params.Limit < int64(end-start) {
			end = start + int(*params.Limit)
		}
		content = strings.Join(lines[start:end], "\n")
	}
	return acp.ReadTextFileResponse{Content: content}, nil
}

// writeTextFile writes to disk. Skeleton: gated to agent cwd in the future.
func (a *AgentProc) writeTextFile(params acp.WriteTextFileRequest) error {
	if !filepath.IsAbs(params.Path) {
		return fmt.Errorf("path must be absolute: %s", params.Path)
	}
	if err := os.MkdirAll(filepath.Dir(params.Path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(params.Path, []byte(params.Content), 0o644) //nolint:gosec // ditto
}

// withOrigin merges the origin carried by ctx (see package origin) into a
// request's _meta. No origin leaves meta untouched, so callers that never
// set one put nothing new on the wire.
func withOrigin(ctx context.Context, meta map[string]any) map[string]any {
	o, _ := origin.From(ctx)
	return o.Merge(meta)
}

// originOnly keeps just the origin entry of a recorded session/new _meta,
// for re-sending on session/resume and session/load after a respawn. It is
// the creating call's origin, not the in-flight prompt's.
func originOnly(meta map[string]any) map[string]any {
	o, _ := origin.FromMeta(meta)
	return o.Merge(nil)
}
