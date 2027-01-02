// Package state maps relay conversation keys to ACP sessions and stable cwd dirs.
package state

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/kfet/acp-kit/client"
	kitlog "github.com/kfet/acp-kit/log"
)

// Agent is the subset of *client.AgentProc needed by Manager.
type Agent interface {
	Caps() client.Caps
	NewSession(ctx context.Context, cwd string, sink client.SessionUpdateSink, systemPromptBlocks []acp.ContentBlock) (acp.SessionId, error)
	ResumeSession(ctx context.Context, cwd string, sid acp.SessionId, sink client.SessionUpdateSink) error
	Cancel(ctx context.Context, sid acp.SessionId) error
	DropSession(sid acp.SessionId)
	RebindSink(sid acp.SessionId, sink client.SessionUpdateSink)
}

// SystemPromptResumer is optionally implemented by an Agent to carry the
// session's system prompt on session/resume. The stable ACP system-prompt
// capability asks clients to re-send the prompt on every lifecycle
// request; when the Agent implements this (as *client.AgentProc does),
// Manager resumes through it. Agents that do not keep working through
// plain ResumeSession.
type SystemPromptResumer interface {
	ResumeSessionWithSystemPrompt(ctx context.Context, cwd string, sid acp.SessionId, sink client.SessionUpdateSink, systemPromptBlocks []acp.ContentBlock) error
}

// CwdFor returns and creates the stable cwd for key. A custom CwdFor is
// responsible for its own path validation and mkdirs. The default stores each
// key as one safe path component under <StateDir>/convs/<key>.
type CwdFor func(stateDir, key string) (string, error)

// Config configures a Manager.
type Config struct {
	Agent       Agent
	StateDir    string
	IdleTimeout time.Duration // 0 => 30 minutes

	// CwdFor optionally overrides cwd layout. If nil, keys must be single safe
	// path components and are stored under <StateDir>/convs/<key>.
	CwdFor CwdFor

	// AdoptUnownedSessions turns on the resume fallback (see
	// SessionLister). Set it only when each conversation has its own
	// cwd: with a shared cwd the fallback can give one conversation
	// another's session.
	AdoptUnownedSessions bool

	// SystemPrompt is durable per-session instruction text. If Provider is set,
	// it is called for each new/resumed session and overrides SystemPrompt.
	SystemPrompt         string
	SystemPromptProvider func() string

	// SystemPromptForKey, if set, resolves the durable system prompt per
	// conversation key. It takes precedence over SystemPromptProvider and
	// SystemPrompt and is evaluated at session creation/resume. Use it for
	// per-conversation persona (e.g. a different prompt per Slack channel).
	SystemPromptForKey func(key string) string
}

// Session holds manager-side state for one ACP session.
type Session struct {
	Key       string
	SessionID acp.SessionId
	Cwd       string

	// Mu serializes prompt submission for this session. ACP allows one
	// outstanding prompt per session at a time. Hold it for the whole turn:
	// idle GC closes a session only when Mu is free.
	Mu sync.Mutex

	lastUsed                  time.Time
	systemPrompt              string
	pendingSystemPromptInline bool
}

// Manager owns the key -> session map, stable cwd allocation, best-effort
// resume, and idle GC. GC drops in-memory sessions but never deletes cwd dirs.
type Manager struct {
	cfg Config

	root *os.Root

	mu    sync.Mutex
	byKey map[string]*Session
	fresh map[string]bool // keys Reset since their last session: skip resume once
}

// New constructs a Manager. Call Run(ctx) to start idle GC.
func New(cfg Config) (*Manager, error) {
	if cfg.Agent == nil {
		return nil, fmt.Errorf("state: nil agent")
	}
	if cfg.StateDir == "" {
		return nil, fmt.Errorf("state: empty StateDir")
	}
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = 30 * time.Minute
	}
	if err := os.MkdirAll(cfg.StateDir, 0o755); err != nil {
		return nil, fmt.Errorf("mkdir state dir: %w", err)
	}
	root, err := os.OpenRoot(cfg.StateDir)
	if err != nil {
		return nil, fmt.Errorf("open state dir as root: %w", err)
	}
	return &Manager{cfg: cfg, root: root, byKey: make(map[string]*Session), fresh: make(map[string]bool)}, nil
}

// Close releases the os.Root handle used by the default cwd allocator.
func (m *Manager) Close() error {
	m.mu.Lock()
	root := m.root
	m.root = nil
	m.mu.Unlock()
	if root == nil {
		return nil
	}
	return root.Close()
}

// StateDir returns the configured state root.
func (m *Manager) StateDir() string { return m.cfg.StateDir }

// Agent returns the underlying ACP agent.
func (m *Manager) Agent() Agent { return m.cfg.Agent }

// GetOrCreate returns an existing session for key or creates/resumes one.
func (m *Manager) GetOrCreate(ctx context.Context, key string, sink client.SessionUpdateSink) (*Session, error) {
	m.mu.Lock()
	if s, ok := m.byKey[key]; ok {
		s.lastUsed = time.Now()
		m.mu.Unlock()
		m.cfg.Agent.RebindSink(s.SessionID, sink)
		return s, nil
	}
	fresh := m.fresh[key]
	m.mu.Unlock()

	cwd, err := m.cwdFor(key)
	if err != nil {
		return nil, err
	}

	sys := m.systemPrompt(key)
	caps := m.cfg.Agent.Caps()
	// An agent with either system-prompt path (the stable ACP capability
	// or the deprecated acp-kit _meta extension) gets the prompt as
	// blocks; the client package picks the wire form. Only an agent with
	// neither needs the inline fallback, on a new session and re-armed on
	// resume alike: with the stable capability the prompt is re-sent on
	// resume, and a legacy agent restores it itself.
	var sysBlocks []acp.ContentBlock
	pendingInline := false
	if sys != "" {
		if caps.SystemPrompt {
			sysBlocks = []acp.ContentBlock{acp.TextBlock(sys)}
		} else {
			pendingInline = true
		}
	}
	var sid acp.SessionId
	resumed := false
	if !fresh {
		sid, resumed = m.tryResume(ctx, key, caps, cwd, sink, sysBlocks)
	}
	if !resumed {
		var nerr error
		sid, nerr = m.cfg.Agent.NewSession(ctx, cwd, sink, sysBlocks)
		if nerr != nil {
			return nil, fmt.Errorf("new acp session: %w", nerr)
		}
	}

	s := &Session{Key: key, SessionID: sid, Cwd: cwd, lastUsed: time.Now(), systemPrompt: sys, pendingSystemPromptInline: pendingInline}
	m.mu.Lock()
	defer m.mu.Unlock()
	if other, ok := m.byKey[key]; ok {
		if sid != other.SessionID { // both may have resumed the same saved id
			m.cfg.Agent.DropSession(sid)
		}
		other.lastUsed = time.Now()
		delete(m.fresh, key)
		m.cfg.Agent.RebindSink(other.SessionID, sink)
		return other, nil
	}
	m.byKey[key] = s
	delete(m.fresh, key)
	m.saveSessionID(key, sid)
	if resumed {
		kitlog.Debugf("state: resumed session %s for %s in %s", sid, key, cwd)
	} else {
		kitlog.Debugf("state: new session %s for %s in %s", sid, key, cwd)
	}
	return s, nil
}

// Touch marks a session as recently used.
func (m *Manager) Touch(s *Session) {
	m.mu.Lock()
	s.lastUsed = time.Now()
	m.mu.Unlock()
}

// Live reports key's live ACP session id and when it was last used,
// without creating a session. ok is false when key has no live session
// (never started, or reaped by idle GC). It exists for read-only status
// reports, which must not spawn a session as a side effect.
func (m *Manager) Live(key string) (sid acp.SessionId, lastUsed time.Time, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.byKey[key]
	if !ok {
		return "", time.Time{}, false
	}
	return s.SessionID, s.lastUsed, true
}

// Cancel sends session/cancel if key has a live session.
func (m *Manager) Cancel(ctx context.Context, key string) {
	m.mu.Lock()
	s, ok := m.byKey[key]
	m.mu.Unlock()
	if !ok {
		return
	}
	_ = m.cfg.Agent.Cancel(ctx, s.SessionID)
}

// Reset drops key's live session so the next GetOrCreate starts a NEW
// one: the resume tier is skipped once, or it would simply reload the
// session being discarded. The cwd is kept. It never errors; the error
// return satisfies convo.Resetter.
func (m *Manager) Reset(key string) error {
	m.mu.Lock()
	s, ok := m.byKey[key]
	delete(m.byKey, key)
	m.fresh[key] = true
	m.mu.Unlock()
	if ok {
		m.cfg.Agent.DropSession(s.SessionID)
	}
	return nil
}

// Run drives idle GC until ctx is cancelled.
func (m *Manager) Run(ctx context.Context) {
	period := m.cfg.IdleTimeout / 4
	if period <= 0 {
		period = time.Minute
	}
	t := time.NewTicker(period)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.GCOnce()
		}
	}
}

// SessionCloser is optionally implemented by an Agent (as *client.AgentProc
// does) to free an agent-side session's resources. GCOnce calls it,
// best-effort, before dropping a stale session.
type SessionCloser interface {
	CloseSession(ctx context.Context, sid acp.SessionId) error
}

// gcCloseTimeout bounds each best-effort CloseSession call made by GCOnce.
const gcCloseTimeout = 5 * time.Second

// GCOnce drops stale in-memory sessions and leaves their cwd dirs intact.
// A session whose Mu is held has a running turn and is never stale, however
// long the turn takes.
// When the Agent implements SessionCloser, each stale session is first
// closed on the agent (errors are logged and ignored) so the agent can
// free its per-session subprocesses.
func (m *Manager) GCOnce() {
	cutoff := time.Now().Add(-m.cfg.IdleTimeout)
	m.mu.Lock()
	var stale []*Session
	for key, s := range m.byKey {
		if !s.lastUsed.Before(cutoff) {
			continue
		}
		if !s.Mu.TryLock() { // a turn is running: that is use
			s.lastUsed = time.Now()
			continue
		}
		s.Mu.Unlock()
		stale = append(stale, s)
		delete(m.byKey, key)
	}
	m.mu.Unlock()
	for _, s := range stale {
		kitlog.Debugf("state: GC session %s (%s); cwd %s retained", s.SessionID, s.Key, s.Cwd)
		if c, ok := m.cfg.Agent.(SessionCloser); ok {
			ctx, cancel := context.WithTimeout(context.Background(), gcCloseTimeout)
			if err := c.CloseSession(ctx, s.SessionID); err != nil {
				kitlog.Debugf("state: GC close session %s: %v", s.SessionID, err)
			}
			cancel()
		}
		m.cfg.Agent.DropSession(s.SessionID)
	}
}

// Len returns the number of live sessions.
func (m *Manager) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.byKey)
}

// checkpointFile is the per-conversation checkpoint filename stored under the
// conversation's cwd.
const checkpointFile = ".checkpoint"

// Known reports whether a session for key already exists — either live in
// memory or as a persisted cwd on disk. Disk is the source of truth across
// restarts: the in-memory map is empty after a restart, but cwd dirs survive,
// so a relay that only follows conversations it has been engaged in can use
// Known as a restart-stable membership check.
//
// The disk check uses the default cwd layout (<StateDir>/convs/<key>). When a
// custom CwdFor is configured, Known consults only the in-memory map, since the
// custom layout's existence semantics are the caller's to define.
func (m *Manager) Known(key string) bool {
	m.mu.Lock()
	_, ok := m.byKey[key]
	root := m.root
	m.mu.Unlock()
	if ok {
		return true
	}
	if m.cfg.CwdFor != nil || root == nil {
		return false
	}
	if validateKeyComponent(key) != nil {
		return false
	}
	fi, err := root.Stat(filepath.Join("convs", key))
	return err == nil && fi.IsDir()
}

// Checkpoint returns the opaque checkpoint string persisted for key, or "" if
// none has been set. The Manager stores and returns it verbatim; the relay owns
// its meaning (e.g. a last-processed external event id). Allocates the cwd if
// absent.
func (m *Manager) Checkpoint(key string) (string, error) {
	cwd, err := m.cwdFor(key)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(cwd, checkpointFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read checkpoint: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// SetCheckpoint persists value as the opaque checkpoint for key under its cwd,
// atomically (write-temp + rename). Allocates the cwd if absent.
func (m *Manager) SetCheckpoint(key, value string) error {
	cwd, err := m.cwdFor(key)
	if err != nil {
		return err
	}
	tmp := filepath.Join(cwd, checkpointFile+".tmp")
	if err := os.WriteFile(tmp, []byte(value), 0o644); err != nil {
		return fmt.Errorf("write checkpoint: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(cwd, checkpointFile)); err != nil {
		return fmt.Errorf("commit checkpoint: %w", err)
	}
	return nil
}

// TakePendingSystemPrompt returns inline fallback text for the next user prompt
// and clears the pending flag. Call with s.Mu held.
func (m *Manager) TakePendingSystemPrompt(s *Session) string {
	if !s.pendingSystemPromptInline {
		return ""
	}
	s.pendingSystemPromptInline = false
	return s.systemPrompt
}

func (m *Manager) systemPrompt(key string) string {
	if m.cfg.SystemPromptForKey != nil {
		return strings.TrimSpace(m.cfg.SystemPromptForKey(key))
	}
	if m.cfg.SystemPromptProvider != nil {
		return strings.TrimSpace(m.cfg.SystemPromptProvider())
	}
	return strings.TrimSpace(m.cfg.SystemPrompt)
}

func (m *Manager) cwdFor(key string) (string, error) {
	if m.cfg.CwdFor != nil {
		return m.cfg.CwdFor(m.cfg.StateDir, key)
	}
	if err := validateKeyComponent(key); err != nil {
		return "", fmt.Errorf("key %q: %w", key, err)
	}
	if m.root == nil {
		return "", fmt.Errorf("state: closed")
	}
	rel := filepath.Join("convs", key)
	// key is a single validated path component, so this cannot escape StateDir;
	// the os.Root handle provides defense-in-depth against future bugs.
	if err := mkdirAll(m.root, rel); err != nil {
		return "", fmt.Errorf("mkdir cwd: %w", err)
	}
	return filepath.Join(m.cfg.StateDir, rel), nil
}

func validateKeyComponent(s string) error {
	if s == "" {
		return fmt.Errorf("empty")
	}
	if s == "." || s == ".." {
		return fmt.Errorf("reserved name")
	}
	if strings.ContainsAny(s, `/\\`) || strings.ContainsRune(s, 0) {
		return fmt.Errorf("contains path separator or null byte")
	}
	if s[0] == '.' {
		return fmt.Errorf("leading dot")
	}
	return nil
}

// sessionFile holds the ACP session id of a conversation, under the
// conversation's own dir (<StateDir>/convs/<key>), not under its cwd: a
// custom CwdFor may give many conversations one cwd, and the id must
// stay bound to exactly one conversation. The id is an opaque string.
const sessionFile = ".session"

func sessionPath(key string) string { return filepath.Join("convs", key, sessionFile) }

// savedSessionID returns the session id persisted for key, or "" if none.
func (m *Manager) savedSessionID(key string) string {
	if validateKeyComponent(key) != nil || m.root == nil {
		return ""
	}
	b, err := m.root.ReadFile(sessionPath(key))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			kitlog.Debugf("state: read session id for %s: %v", key, err)
		}
		return ""
	}
	return strings.TrimSpace(string(b))
}

// saveSessionID persists sid as the session of key (write-temp + rename).
// Failure is logged only: the session works, it just will not resume
// after a restart. Call with m.mu held.
func (m *Manager) saveSessionID(key string, sid acp.SessionId) {
	if validateKeyComponent(key) != nil || m.root == nil {
		kitlog.Debugf("state: session id for %q not persisted: key is not a single path component", key)
		return
	}
	if err := writeAtomic(m.root, sessionPath(key), []byte(sid)); err != nil {
		kitlog.Debugf("state: persist session id for %s: %v", key, err)
	}
}

func writeAtomic(root *os.Root, rel string, data []byte) error {
	if err := mkdirAll(root, filepath.Dir(rel)); err != nil {
		return err
	}
	tmp := rel + ".tmp"
	if err := root.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return root.Rename(tmp, rel)
}

// SessionLister is optional on Agent. When Config.AdoptUnownedSessions
// is set and the agent implements it and advertises session/list, tryResume falls back to the newest session in
// the conversation's cwd that no other conversation owns. This keeps
// conversations whose id was never saved (state from before acp-kit
// v0.55.1, or a fork filed by an older consumer) on their session.
type SessionLister interface {
	ListSessions(ctx context.Context, cwd string) ([]client.SessionInfo, error)
}

// SavedSession returns the session id persisted for key, or "" if none.
func (m *Manager) SavedSession(key string) acp.SessionId {
	return acp.SessionId(m.savedSessionID(key))
}

// AdoptSession binds sid to key: the next GetOrCreate for key resumes
// sid. Use it after the consumer creates a session outside the manager
// (for example session/fork for a branch conversation). It fails when
// key is live, because a live conversation already has its session.
func (m *Manager) AdoptSession(key string, sid acp.SessionId) error {
	if err := validateKeyComponent(key); err != nil {
		return err
	}
	if sid == "" {
		return errors.New("state: adopt: empty session id")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.byKey[key]; ok {
		return fmt.Errorf("state: adopt: conversation %s is live", key)
	}
	if m.root == nil {
		return errors.New("state: adopt: manager is closed")
	}
	return writeAtomic(m.root, sessionPath(key), []byte(sid))
}

// tryResume resumes the session id saved for key. When there is no
// saved id, or it cannot be resumed, it falls back to the newest session
// in cwd that no other conversation has saved (see SessionLister).
func (m *Manager) tryResume(ctx context.Context, key string, caps client.Caps, cwd string, sink client.SessionUpdateSink, sysBlocks []acp.ContentBlock) (acp.SessionId, bool) {
	if !caps.ResumeSession {
		return "", false
	}
	saved := m.SavedSession(key)
	if saved != "" && m.resume(ctx, cwd, saved, sink, sysBlocks) {
		return saved, true
	}
	sid := m.adoptable(ctx, key, caps, cwd, saved)
	if sid == "" || !m.resume(ctx, cwd, sid, sink, sysBlocks) {
		return "", false
	}
	kitlog.Debugf("state: %s adopted session %s, the newest unowned one in %s", key, sid, cwd)
	return sid, true
}

func (m *Manager) resume(ctx context.Context, cwd string, sid acp.SessionId, sink client.SessionUpdateSink, sysBlocks []acp.ContentBlock) bool {
	var err error
	if r, ok := m.cfg.Agent.(SystemPromptResumer); ok && sysBlocks != nil {
		err = r.ResumeSessionWithSystemPrompt(ctx, cwd, sid, sink, sysBlocks)
	} else {
		err = m.cfg.Agent.ResumeSession(ctx, cwd, sid, sink)
	}
	if err != nil {
		kitlog.Debugf("state: resume %s in %s: %v", sid, cwd, err)
		return false
	}
	return true
}

// adoptable picks the newest session in cwd that is not failed and not
// saved by another conversation, or "".
func (m *Manager) adoptable(ctx context.Context, key string, caps client.Caps, cwd string, failed acp.SessionId) acp.SessionId {
	lister, ok := m.cfg.Agent.(SessionLister)
	if !ok || !caps.ListSessions || !m.cfg.AdoptUnownedSessions {
		return ""
	}
	list, err := lister.ListSessions(ctx, cwd)
	if err != nil {
		kitlog.Debugf("state: list sessions for %s: %v", cwd, err)
		return ""
	}
	owned := m.ownedSessions(key)
	for _, info := range list {
		sid := acp.SessionId(info.SessionId)
		if sid != "" && sid != failed && !owned[sid] {
			return sid
		}
	}
	return ""
}

// ownedSessions is the set of session ids saved by conversations other
// than key, plus the ids of live sessions of other conversations.
func (m *Manager) ownedSessions(key string) map[acp.SessionId]bool {
	owned := map[acp.SessionId]bool{}
	var entries []fs.DirEntry
	if root := m.root; root != nil {
		entries, _ = fs.ReadDir(root.FS(), "convs")
	}
	for _, e := range entries {
		if e.IsDir() && e.Name() != key {
			if sid := m.savedSessionID(e.Name()); sid != "" {
				owned[acp.SessionId(sid)] = true
			}
		}
	}
	m.mu.Lock()
	for k, s := range m.byKey {
		if k != key {
			owned[s.SessionID] = true
		}
	}
	m.mu.Unlock()
	return owned
}

// mkdirAll is root.MkdirAll that tolerates a concurrent creator.
// os.Root.MkdirAll fails with "file exists" when another goroutine
// creates a missing parent between its check and its mkdir (two new
// conversations at once); the retry finds that parent made. Each retry
// gets one level further, so depth bounds the loop.
func mkdirAll(root interface {
	MkdirAll(string, fs.FileMode) error
}, rel string) error {
	err := root.MkdirAll(rel, 0o755)
	for range strings.Count(filepath.ToSlash(rel), "/") + 1 {
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		err = root.MkdirAll(rel, 0o755)
	}
	return err
}
