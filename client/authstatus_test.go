package client

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

// authAgent fakes an agent advertising auth.status / auth.logout.
type authAgent struct {
	mu      sync.Mutex
	caps    map[string]any
	fail    bool
	logouts int
}

func (f *authAgent) handle(_ context.Context, method string, _ json.RawMessage) (any, *acp.RequestError) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case acp.AgentMethodInitialize:
		return map[string]any{"protocolVersion": acp.ProtocolVersionNumber, "agentCapabilities": map[string]any{"auth": f.caps}}, nil
	case acp.AgentMethodAuthStatus, acp.AgentMethodLogout:
		if f.fail {
			return nil, acp.NewInternalError(nil)
		}
		if method == acp.AgentMethodLogout {
			f.logouts++
			return map[string]any{}, nil
		}
		return map[string]any{"state": "authenticated", "accounts": []any{
			map[string]any{"label": "Work", "email": "e", "name": "n", "organization": "o", "description": "d", "active": true},
			map[string]any{"label": "Key"},
		}}, nil
	}
	return nil, acp.NewMethodNotFound(method)
}

func TestParseCapsAuthStatusLogout(t *testing.T) {
	c := parseCaps(json.RawMessage(`{"agentCapabilities":{"auth":{"status":{},"logout":{}}}}`))
	if !c.AuthStatus || !c.Logout {
		t.Fatalf("caps %+v", c)
	}
	c = parseCaps(json.RawMessage(`{"agentCapabilities":{"auth":{"status":null,"logout":true}}}`))
	if c.AuthStatus || c.Logout {
		t.Fatalf("caps %+v", c)
	}
}

func TestAuthStatusAndLogout(t *testing.T) {
	ctx := context.Background()
	var got []AuthStatus
	var gmu sync.Mutex
	f := &authAgent{caps: map[string]any{"status": map[string]any{}, "logout": map[string]any{}}}
	pc := startPaired(t, Config{Command: []string{"x"}, Logger: discardLogger(), OnAuthStatus: func(s AuthStatus) {
		gmu.Lock()
		got = append(got, s)
		gmu.Unlock()
	}}, f.handle)
	a := pc.agent
	if _, ok := a.LastAuthStatus(); ok {
		t.Fatal("no status yet")
	}
	if !a.SupportsAuthStatus() {
		t.Fatal("cap")
	}
	st, err := a.AuthStatus(ctx)
	if err != nil || st.State != AuthAuthenticated || st.NeedsLogin() || len(st.Accounts) != 2 {
		t.Fatalf("st=%+v err=%v", st, err)
	}
	want := AuthAccount{Label: "Work", Name: "n", Email: "e", Organization: "o", Description: "d", Active: true}
	if st.Accounts[0] != want || st.Accounts[1] != (AuthAccount{Label: "Key"}) {
		t.Fatalf("accounts %+v", st.Accounts)
	}
	if last, ok := a.LastAuthStatus(); !ok || last.State != AuthAuthenticated {
		t.Fatalf("last %+v", last)
	}
	if err := a.Logout(ctx); err != nil || f.logouts != 1 { //nolint:staticcheck // read after the reply
		t.Fatalf("logout err=%v n=%d", err, f.logouts)
	}
	// auth/status_update from the agent.
	if err := pc.fake.SendNotification(ctx, acp.ClientMethodAuthStatusUpdate, map[string]any{"state": "unauthenticated"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "status update", func() bool { s, _ := a.LastAuthStatus(); return s.NeedsLogin() })
	// Malformed update: dropped.
	_ = pc.fake.SendNotification(ctx, acp.ClientMethodAuthStatusUpdate, []int{1})
	gmu.Lock()
	n := len(got)
	gmu.Unlock()
	if n < 2 {
		t.Fatalf("callbacks %d", n)
	}
	f.mu.Lock()
	f.fail = true
	f.mu.Unlock()
	if _, err := a.AuthStatus(ctx); err == nil {
		t.Fatal("want error")
	}
	if err := a.Logout(ctx); err == nil {
		t.Fatal("want error")
	}
}

func TestAuthStatusUnsupported(t *testing.T) {
	ctx := context.Background()
	f := &authAgent{caps: map[string]any{}}
	pc := startPaired(t, Config{Command: []string{"x"}, Logger: discardLogger()}, f.handle)
	if _, err := pc.agent.AuthStatus(ctx); !errors.Is(err, ErrAuthStatusUnsupported) {
		t.Fatalf("err=%v", err)
	}
	if err := pc.agent.Logout(ctx); !errors.Is(err, ErrLogoutUnsupported) {
		t.Fatalf("err=%v", err)
	}
	// No OnAuthStatus callback: the update is still recorded.
	pc.agent.handleAuthStatusUpdate(json.RawMessage(`{"state":"not_required"}`))
	if s, ok := pc.agent.LastAuthStatus(); !ok || s.State != AuthNotRequired {
		t.Fatalf("last %+v", s)
	}
}

func TestStableNoticeRoutedToNoticeSink(t *testing.T) {
	sink := &noticeSink{}
	a := newAgentWithSink("s1", sink)
	for _, raw := range []string{
		`{"sessionId":"s1","update":{"sessionUpdate":"notice","severity":"warning","title":"MCP down","description":"github unavailable"}}`,
		`{"sessionId":"s1","update":{"sessionUpdate":"notice","severity":"info","title":"hi"}}`,
	} {
		if _, rerr := a.dispatch(context.Background(), acp.ClientMethodSessionUpdate, json.RawMessage(raw)); rerr != nil {
			t.Fatal(rerr)
		}
	}
	if len(sink.updates) != 0 || len(sink.notices) != 2 {
		t.Fatalf("updates=%d notices=%+v", len(sink.updates), sink.notices)
	}
	if n := sink.notices[0]; n.Level != NoticeLevelWarning || n.Kind != NoticeKindSession || n.Text != "MCP down — github unavailable" || n.SessionId != "s1" {
		t.Fatalf("notice %+v", n)
	}
	if sink.notices[1].Text != "hi" {
		t.Fatalf("notice %+v", sink.notices[1])
	}
}
