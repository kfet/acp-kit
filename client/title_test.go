package client

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

func TestParseCapsSessionTitle(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"agentCapabilities":{"sessionCapabilities":{"title":{}}}}`:   true,
		`{"agentCapabilities":{"sessionCapabilities":{"title":null}}}`: false,
		`{"agentCapabilities":{"sessionCapabilities":{"title":true}}}`: false,
		`{"agentCapabilities":{}}`:                                     false,
	} {
		if got := parseCaps(json.RawMessage(raw)).SessionTitle; got != want {
			t.Errorf("%s: SessionTitle = %v, want %v", raw, got, want)
		}
	}
}

type titleAgent struct {
	caps map[string]any
	mu   sync.Mutex
	reqs []acp.UnstableSetSessionTitleRequest
	fail bool
}

func (f *titleAgent) handle(_ context.Context, method string, params json.RawMessage) (any, *acp.RequestError) {
	switch method {
	case acp.AgentMethodInitialize:
		return map[string]any{"protocolVersion": acp.ProtocolVersionNumber, "agentCapabilities": map[string]any{"sessionCapabilities": f.caps}}, nil
	case acp.AgentMethodSessionNew:
		return map[string]any{"sessionId": "s1"}, nil
	case acp.AgentMethodSessionSetTitle:
		f.mu.Lock()
		fail := f.fail
		f.mu.Unlock()
		if fail {
			return nil, acp.NewInvalidParams(map[string]any{"error": "empty"})
		}
		var p acp.UnstableSetSessionTitleRequest
		_ = json.Unmarshal(params, &p)
		f.mu.Lock()
		f.reqs = append(f.reqs, p)
		f.mu.Unlock()
		return map[string]any{"title": strings.TrimSpace(p.Title)}, nil
	}
	return nil, acp.NewMethodNotFound(method)
}

func (f *titleAgent) setFail(v bool) {
	f.mu.Lock()
	f.fail = v
	f.mu.Unlock()
}

func (f *titleAgent) requests() []acp.UnstableSetSessionTitleRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]acp.UnstableSetSessionTitleRequest(nil), f.reqs...)
}

func TestSetTitleUnsupported(t *testing.T) {
	f := &titleAgent{caps: map[string]any{}}
	pc := startPaired(t, Config{Command: []string{"x"}}, f.handle)
	_, err := pc.agent.SetTitle(context.Background(), "s1", "x")
	if !errors.Is(err, ErrTitleUnsupported) {
		t.Fatalf("err = %v", err)
	}
	if len(f.requests()) != 0 {
		t.Fatalf("sent %d requests without capability", len(f.reqs))
	}
}

func TestSetTitle(t *testing.T) {
	ctx := context.Background()
	f := &titleAgent{caps: map[string]any{"title": map[string]any{}}}
	pc := startPaired(t, Config{Command: []string{"x"}}, f.handle)
	a := pc.agent
	sid, err := a.NewSession(ctx, "/cwd", &recSink{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := a.SessionTitle(sid); ok {
		t.Fatal("title before any report")
	}
	// An agent-generated title arrives.
	_ = a.sessionUpdate(ctx, acp.SessionNotification{SessionId: sid, Update: acp.SessionUpdate{
		SessionInfoUpdate: &acp.SessionSessionInfoUpdate{Title: acp.PatchSet("generated")},
	}})
	if got, _ := a.SessionTitle(sid); got != "generated" {
		t.Fatalf("title = %q", got)
	}
	// An update without a title leaves it alone.
	_ = a.sessionUpdate(ctx, acp.SessionNotification{SessionId: sid, Update: acp.SessionUpdate{
		SessionInfoUpdate: &acp.SessionSessionInfoUpdate{UpdatedAt: acp.PatchSet("2026-12-11T00:00:00Z")},
	}})
	if got, _ := a.SessionTitle(sid); got != "generated" {
		t.Fatalf("title lost: %q", got)
	}
	got, err := a.SetTitle(ctx, sid, "  mine  ")
	if err != nil || got != "mine" {
		t.Fatalf("SetTitle = %q, %v", got, err)
	}
	if reqs := f.requests(); len(reqs) != 1 || reqs[0].SessionId != sid || reqs[0].Title != "  mine  " {
		t.Fatalf("reqs = %+v", reqs)
	}
	if got, _ := a.SessionTitle(sid); got != "mine" {
		t.Fatalf("stored title = %q", got)
	}
	// null clears.
	_ = a.sessionUpdate(ctx, acp.SessionNotification{SessionId: sid, Update: acp.SessionUpdate{
		SessionInfoUpdate: &acp.SessionSessionInfoUpdate{Title: acp.PatchNull[string]()},
	}})
	if _, ok := a.SessionTitle(sid); ok {
		t.Fatal("null did not clear title")
	}
	// Agent rejection surfaces as an error.
	f.setFail(true)
	if _, err := a.SetTitle(ctx, sid, " "); err == nil {
		t.Fatal("want error")
	}
	f.setFail(false)
	a.DropSession(sid)
	// SetTitle on an untracked session does not record a title.
	if _, err := a.SetTitle(ctx, sid, "late"); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.SessionTitle(sid); ok {
		t.Fatal("title survives DropSession")
	}
}

func TestSetTitleDeadAgent(t *testing.T) {
	f := &titleAgent{caps: map[string]any{"title": map[string]any{}}}
	pc := startPaired(t, Config{Command: []string{"x"}}, f.handle)
	a := pc.agent
	done := make(chan struct{})
	close(done)
	a.mu.Lock()
	a.cur = &gen{done: done, err: ErrAgentClosed}
	a.mu.Unlock()
	if _, err := a.SetTitle(context.Background(), "s1", "x"); !errors.Is(err, ErrAgentDied) {
		t.Fatalf("err = %v", err)
	}
}
