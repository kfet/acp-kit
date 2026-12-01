package command

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/kfet/acp-kit/client"
)

// waitAuth is a thread-safe Authenticator + SessionAuthenticator +
// AuthWaiter whose WaitAuth blocks until the test releases it.
type waitAuth struct {
	mu      sync.Mutex
	calls   []sessCall
	start   client.AuthResult // reply to call 1
	release chan reply        // one WaitAuth result per release
	waits   chan sessCall     // records each WaitAuth
	noWait  bool              // agent did not announce _meta.auth.wait
	// classify, when set, announces _meta.auth.classify and answers
	// each ClassifyAuth.
	classify func(text string) (client.AuthResult, error)
	texts    []string // ClassifyAuth texts, in order
}

func newWaitAuth(id string) *waitAuth {
	return &waitAuth{
		start:   client.AuthResult{State: "needs_redirect", ID: id, URL: "https://auth"},
		release: make(chan reply, 1),
		waits:   make(chan sessCall, 4),
	}
}

func (w *waitAuth) AuthMethods() []client.AuthMethod { return newFake().methods }
func (w *waitAuth) Authenticate(ctx context.Context, methodID, id, redirect string, cancel bool) (client.AuthResult, error) {
	return w.AuthenticateSession(ctx, "", methodID, id, redirect, cancel)
}
func (w *waitAuth) AuthenticateSession(_ context.Context, sid, methodID, id, redirect string, cancel bool) (client.AuthResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, sessCall{sid, call{methodID, id, redirect, cancel}})
	if id == "" && !cancel {
		return w.start, nil
	}
	return client.AuthResult{State: "ok"}, nil
}
func (w *waitAuth) WaitAuth(_ context.Context, sid, methodID, id string) (client.AuthResult, error) {
	w.waits <- sessCall{sid, call{method: methodID, id: id}}
	r := <-w.release
	return r.res, r.err
}
func (w *waitAuth) SupportsAuthWait() bool     { return !w.noWait }
func (w *waitAuth) SupportsAuthClassify() bool { return w.classify != nil }
func (w *waitAuth) ClassifyAuth(_ context.Context, sid, methodID, id, text string) (client.AuthResult, error) {
	w.mu.Lock()
	w.texts = append(w.texts, text)
	w.mu.Unlock()
	return w.classify(text)
}
func (w *waitAuth) snapshot() []sessCall {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]sessCall(nil), w.calls...)
}

// chanPoster records posts.
type chanPoster chan string

func (p chanPoster) PostTo(conv, text string) error { p <- conv + "|" + text; return nil }

func waitBroker(t *testing.T, id string) (*Broker, *waitAuth, chanPoster) {
	t.Helper()
	w := newWaitAuth(id)
	b := New(w)
	p := make(chanPoster, 4)
	b.SetPoster(p)
	return b, w, p
}

func startLogin(t *testing.T, b *Broker, w *waitAuth) {
	t.Helper()
	if _, err := b.Handle(context.Background(), "c1", "!login anthropic"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-w.waits:
	case <-time.After(2 * time.Second):
		t.Fatal("broker never waited for the login")
	}
}

func recv(t *testing.T, p chanPoster) string {
	t.Helper()
	select {
	case s := <-p:
		return s
	case <-time.After(2 * time.Second):
		t.Fatal("no post")
		return ""
	}
}

func waitNoPending(t *testing.T, b *Broker) {
	t.Helper()
	for i := 0; b.HasPending("c1"); i++ {
		if i > 200 {
			t.Fatal("pending login never dropped")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestLoginWait_OutOfBandOutcomes(t *testing.T) {
	cases := []struct {
		r    reply
		want string
	}{
		{reply{res: client.AuthResult{State: "ok"}}, "c1|✅ Signed in to anthropic."},
		{reply{res: client.AuthResult{State: "cancelled"}}, "c1|Login to anthropic was cancelled."},
		{reply{err: errors.New("expired")}, "c1|❌ Login to anthropic failed: expired"},
	}
	for _, tc := range cases {
		b, w, p := waitBroker(t, "auth-1")
		startLogin(t, b, w)
		w.release <- tc.r
		if got := recv(t, p); !strings.HasPrefix(got, tc.want) {
			t.Fatalf("post = %q, want prefix %q", got, tc.want)
		}
		waitNoPending(t, b)
		// The next message goes to the agent.
		if out, _ := b.Handle(context.Background(), "c1", "hello there"); out != nil {
			t.Fatalf("next message consumed: %+v", out)
		}
	}
}

func TestLoginWait_RekeyedConversation(t *testing.T) {
	b, w, p := waitBroker(t, "auth-1")
	startLogin(t, b, w)
	b.Rekey("c1", "c2")
	w.release <- reply{res: client.AuthResult{State: "ok"}}
	if got := recv(t, p); got != "c2|✅ Signed in to anthropic." {
		t.Fatalf("post = %q", got)
	}
}

func TestLoginWait_PasteWinsNoDoublePost(t *testing.T) {
	b, w, p := waitBroker(t, "auth-1")
	startLogin(t, b, w)
	out, _ := b.Handle(context.Background(), "c1", "https://cb?code=x")
	if out == nil || !strings.Contains(out.Text, "Authenticated") {
		t.Fatalf("complete: %+v", out)
	}
	w.release <- reply{res: client.AuthResult{State: "ok"}}
	select {
	case s := <-p:
		t.Fatalf("waiter posted after paste: %q", s)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestLoginWait_OldAgentStartsSecondLogin(t *testing.T) {
	b, w, p := waitBroker(t, "auth-1")
	startLogin(t, b, w)
	w.release <- reply{res: client.AuthResult{State: "needs_redirect", ID: "auth-2"}}
	for i := 0; ; i++ {
		c := w.snapshot()
		if l := c[len(c)-1]; l.cancel && l.id == "auth-2" {
			break
		}
		if i > 200 {
			t.Fatalf("stray login not cancelled: %+v", c)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !b.HasPending("c1") {
		t.Fatal("paste flow lost on an old agent")
	}
	select {
	case s := <-p:
		t.Fatalf("unexpected post %q", s)
	default:
	}
	// Same id or none: nothing to cancel.
	for _, id := range []string{"auth-1", ""} {
		b2, w2, _ := waitBroker(t, "auth-1")
		startLogin(t, b2, w2)
		w2.release <- reply{res: client.AuthResult{State: "needs_redirect", ID: id}}
		time.Sleep(20 * time.Millisecond)
		if n := len(w2.snapshot()); n != 1 {
			t.Fatalf("id %q: calls = %d", id, n)
		}
	}
}

func TestLoginWait_MCP(t *testing.T) {
	w := newWaitAuth("auth-m")
	b := New(w)
	p := make(chanPoster, 2)
	b.SetController(&locCtrl{
		fakeCtrl: fakeCtrl{agentCmds: []client.CommandInfo{{Name: "mcp"}}},
		sids:     map[string]string{"c1": "sess-1"},
	})
	b.SetPoster(p)
	if out, _ := b.Handle(context.Background(), "c1", "!mcp login gh"); out == nil {
		t.Fatal("mcp login not handled")
	}
	got := <-w.waits
	if got.sessionID != "sess-1" || got.method != "mcp:gh" || got.id != "auth-m" {
		t.Fatalf("wait = %+v", got)
	}
	w.release <- reply{res: client.AuthResult{State: "ok"}}
	if s := recv(t, p); s != "c1|"+mcpAuthorised("gh") {
		t.Fatalf("post = %q", s)
	}
}

func TestLoginWait_NotWatched(t *testing.T) {
	// No poster: no waiter.
	w := newWaitAuth("auth-1")
	b := New(w)
	_, _ = b.Handle(context.Background(), "c1", "!login anthropic")
	// No login id: no waiter.
	w2 := newWaitAuth("")
	b2 := New(w2)
	b2.SetPoster(make(chanPoster, 1))
	_, _ = b2.Handle(context.Background(), "c1", "!login anthropic")
	select {
	case <-w.waits:
		t.Fatal("waited without a poster")
	case <-w2.waits:
		t.Fatal("waited without an id")
	case <-time.After(30 * time.Millisecond):
	}
	// Non-waiter Authenticator: nothing either.
	b3 := New(newFake())
	b3.SetPoster(make(chanPoster, 1))
	b3.watchLogin("c1", pendingEntry{methodID: "m", authID: "x"})
}

func verdict(state string, err error) func(string) (client.AuthResult, error) {
	return func(string) (client.AuthResult, error) { return client.AuthResult{State: state}, err }
}

func TestLoginWait_ProseDuringLogin(t *testing.T) {
	// With a poster: forwarded plus a reminder that never echoes the text.
	const secret = "sk-ant-not-a-paste-0123456789"
	b, w, p := waitBroker(t, "auth-1")
	w.classify = verdict("not_a_paste", nil)
	startLogin(t, b, w)
	out, err := b.Handle(context.Background(), "c1", secret)
	if out != nil || err != nil {
		t.Fatalf("prose not forwarded: %+v %v", out, err)
	}
	if s := recv(t, p); !strings.Contains(s, "still waiting") || !strings.Contains(s, "went to the agent") || strings.Contains(s, secret) {
		t.Fatalf("reminder = %q", s)
	}
	if !b.HasPending("c1") {
		t.Fatal("prose ended the login")
	}
	if len(w.texts) != 1 || w.texts[0] != secret {
		t.Fatalf("classified %q", w.texts)
	}
	// A state the relay does not know is treated as not_a_paste.
	w.classify = verdict("mystery", nil)
	if out, _ := b.Handle(context.Background(), "c1", "hello"); out != nil || !b.HasPending("c1") {
		t.Fatalf("unknown state: %+v", out)
	}
	recv(t, p)
	// Without a poster: kept back, and the user is told.
	w2 := newWaitAuth("a")
	w2.classify = verdict("not_a_paste", nil)
	b2 := New(w2)
	_, _ = b2.Handle(context.Background(), "c1", "!login anthropic")
	out, _ = b2.Handle(context.Background(), "c1", "hi there")
	if out == nil || !strings.Contains(out.Text, "not sent") {
		t.Fatalf("out = %+v", out)
	}
}

func TestClassify_Outcomes(t *testing.T) {
	// unknown_login: entry dropped, text forwarded, nothing posted.
	b, w, p := waitBroker(t, "auth-1")
	w.classify = verdict("unknown_login", nil)
	startLogin(t, b, w)
	if out, err := b.Handle(context.Background(), "c1", "hi"); out != nil || err != nil || b.HasPending("c1") {
		t.Fatalf("unknown_login: %+v %v", out, err)
	}
	// A paste the agent accepts ends the login.
	w.classify = verdict("ok", nil)
	startLogin(t, b, w)
	if out, _ := b.Handle(context.Background(), "c1", "code#s"); out == nil || !strings.Contains(out.Text, "Authenticated") || b.HasPending("c1") {
		t.Fatalf("ok: %+v", out)
	}
	// A transport failure keeps the login and does not echo the text.
	w.classify = verdict("", errors.New("broken pipe"))
	startLogin(t, b, w)
	if out, _ := b.Handle(context.Background(), "c1", "code#s"); out == nil || !strings.Contains(out.Text, "still waiting") || strings.Contains(out.Text, "code#s") || !b.HasPending("c1") {
		t.Fatalf("transport: %+v", out)
	}
	b.claim("c1", pendingEntry{methodID: "oauth-anthropic", authID: "auth-1"})
	// A paste that fails token exchange ends it with an error.
	w.classify = verdict("", &acp.RequestError{Code: -32603, Message: "bad code"})
	startLogin(t, b, w)
	if out, _ := b.Handle(context.Background(), "c1", "code#s"); out == nil || !strings.Contains(out.Text, "Login failed") || b.HasPending("c1") {
		t.Fatalf("err: %+v", out)
	}
	// The waiter won the race: the result is not reported twice.
	w.classify = func(string) (client.AuthResult, error) {
		b.claimEntry(pendingEntry{methodID: "oauth-anthropic", authID: "auth-1"})
		return client.AuthResult{State: "ok"}, nil
	}
	startLogin(t, b, w)
	if out, _ := b.Handle(context.Background(), "c1", "code#s"); out != nil {
		t.Fatalf("raced: %+v", out)
	}
	// Commands still win over classification.
	w.classify = verdict("ok", nil)
	startLogin(t, b, w)
	if out, _ := b.Handle(context.Background(), "c1", "!login cancel"); out == nil || b.HasPending("c1") {
		t.Fatalf("cancel: %+v", out)
	}
	select {
	case s := <-p:
		t.Fatalf("unexpected post %q", s)
	default:
	}
	if len(w.texts) != 5 {
		t.Fatalf("texts = %q", w.texts)
	}
}

// Without _meta.auth.classify every message during a login is the paste.
func TestClassify_OldAgentPastes(t *testing.T) {
	b, w, _ := waitBroker(t, "auth-1")
	startLogin(t, b, w)
	if out, _ := b.Handle(context.Background(), "c1", "hello there"); out == nil || b.HasPending("c1") {
		t.Fatalf("out = %+v", out)
	}
	if c := w.snapshot(); c[len(c)-1].redirect != "hello there" {
		t.Fatalf("calls = %+v", c)
	}
}

// Without _meta.auth.wait the broker never waits.
func TestLoginWait_NotAnnounced(t *testing.T) {
	b, w, _ := waitBroker(t, "auth-1")
	w.noWait = true
	_, _ = b.Handle(context.Background(), "c1", "!login anthropic")
	select {
	case <-w.waits:
		t.Fatal("waited without the capability")
	case <-time.After(30 * time.Millisecond):
	}
}

func TestClaim_LostRace(t *testing.T) {
	b := New(newFake())
	e := pendingEntry{methodID: "oauth-anthropic", authID: "a"}
	if out, err := b.complete(context.Background(), "c1", e, "x"); out != nil || err != nil {
		t.Fatalf("complete: %+v", out)
	}
	if out, _ := b.cancel(context.Background(), "c1", e); !strings.Contains(out.Text, "already finished") {
		t.Fatalf("cancel: %+v", out)
	}
	if _, ok := b.claimEntry(e); ok {
		t.Fatal("claimed a missing entry")
	}
}
