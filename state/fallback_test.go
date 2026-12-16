package state

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"github.com/kfet/acp-kit/client"
)

// listAgent lists fixed sessions and fails to resume the ids in bad.
type listAgent struct {
	fakeAgent
	list    []client.SessionInfo
	listErr error
	bad     map[acp.SessionId]bool
}

func (l *listAgent) ListSessions(context.Context, string) ([]client.SessionInfo, error) {
	return l.list, l.listErr
}

func (l *listAgent) ResumeSession(ctx context.Context, cwd string, sid acp.SessionId, sink client.SessionUpdateSink) error {
	_ = l.fakeAgent.ResumeSession(ctx, cwd, sid, sink)
	if l.bad[sid] {
		return errors.New("gone")
	}
	return nil
}

func infos(ids ...string) []client.SessionInfo {
	out := make([]client.SessionInfo, len(ids))
	for i, id := range ids {
		out[i].SessionId = id
	}
	return out
}

var listCaps = client.Caps{ListSessions: true, ResumeSession: true}

// Legacy state with no saved id adopts the newest listed session and saves it.
func TestFallbackAdoptsNewestWhenNoSavedID(t *testing.T) {
	dir := t.TempDir()
	ag := &listAgent{fakeAgent: fakeAgent{caps: listCaps}, list: infos("newest", "older")}
	m := newManagerT(t, Config{Agent: ag, StateDir: dir, AdoptUnownedSessions: true})
	s, err := m.GetOrCreate(context.Background(), "x", stubSink{})
	if err != nil || s.SessionID != "newest" {
		t.Fatalf("sid %v err %v", s, err)
	}
	if got := m.SavedSession("x"); got != "newest" {
		t.Fatalf("saved %q", got)
	}
}

// A saved id that fails to resume falls back to another listed session,
// skipping the failed id and ids owned by other conversations.
func TestFallbackSkipsFailedAndOwned(t *testing.T) {
	dir := t.TempDir()
	seedSession(t, dir, "x", "dead")
	seedSession(t, dir, "other", "theirs")
	ag := &listAgent{fakeAgent: fakeAgent{caps: listCaps}, list: infos("theirs", "dead", "mine"),
		bad: map[acp.SessionId]bool{"dead": true}}
	m := newManagerT(t, Config{Agent: ag, StateDir: dir, AdoptUnownedSessions: true})
	if s, _ := m.GetOrCreate(context.Background(), "x", stubSink{}); s.SessionID != "mine" {
		t.Fatalf("sid %s", s.SessionID)
	}
}

// A live session of another conversation is owned too.
func TestFallbackSkipsLive(t *testing.T) {
	ag := &listAgent{fakeAgent: fakeAgent{caps: listCaps, newID: "fresh"}, list: infos("live")}
	m := newManagerT(t, Config{Agent: ag, AdoptUnownedSessions: true, CwdFor: func(sd, _ string) (string, error) { return sd, nil }})
	m.byKey["y"] = &Session{Key: "y", SessionID: "live"}
	if s, _ := m.GetOrCreate(context.Background(), "x", stubSink{}); s.SessionID != "fresh" {
		t.Fatalf("sid %s", s.SessionID)
	}
}

// No fallback without the list capability, on a list error, when the
// adopted session fails to resume, or for an empty listed id.
func TestFallbackMisses(t *testing.T) {
	cases := map[string]*listAgent{
		"off":     nil,
		"nocap":   {fakeAgent: fakeAgent{caps: client.Caps{ResumeSession: true}}, list: infos("a")},
		"listerr": {fakeAgent: fakeAgent{caps: listCaps}, listErr: errors.New("boom")},
		"badres":  {fakeAgent: fakeAgent{caps: listCaps}, list: infos("a"), bad: map[acp.SessionId]bool{"a": true}},
		"empty":   {fakeAgent: fakeAgent{caps: listCaps}, list: infos("")},
	}
	for name, ag := range cases {
		cfg := Config{Agent: ag, AdoptUnownedSessions: true}
		if ag == nil {
			ag = &listAgent{fakeAgent: fakeAgent{caps: listCaps}, list: infos("a")}
			cfg = Config{Agent: ag}
		}
		m := newManagerT(t, cfg)
		if s, _ := m.GetOrCreate(context.Background(), "x", stubSink{}); s.SessionID != "sess-1" {
			t.Fatalf("%s: sid %s", name, s.SessionID)
		}
	}
}

// AdoptSession binds a session made outside the manager (a fork).
func TestAdoptSession(t *testing.T) {
	dir := t.TempDir()
	ag := &fakeAgent{caps: client.Caps{ResumeSession: true}}
	m := newManagerT(t, Config{Agent: ag, StateDir: dir})
	if err := m.AdoptSession("x", "forked"); err != nil {
		t.Fatal(err)
	}
	if s, _ := m.GetOrCreate(context.Background(), "x", stubSink{}); s.SessionID != "forked" {
		t.Fatalf("sid %s", s.SessionID)
	}
	if err := m.AdoptSession("x", "other"); err == nil {
		t.Fatal("adopt on live conversation succeeded")
	}
	if err := m.AdoptSession("a/b", "s"); err == nil {
		t.Fatal("bad key accepted")
	}
	if err := m.AdoptSession("z", ""); err == nil {
		t.Fatal("empty id accepted")
	}
	_ = m.Close()
	if err := m.AdoptSession("z", "s"); err == nil {
		t.Fatal("adopt after close succeeded")
	}
	if _, err := os.Stat(filepath.Join(dir, "convs", "z")); !os.IsNotExist(err) {
		t.Fatalf("z created: %v", err)
	}
	if m.ownedSessions("q") == nil {
		t.Fatal("nil set")
	}
}
