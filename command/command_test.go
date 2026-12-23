package command

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/kfet/acp-kit/client"
)

// fakeCtrl is a stub command.Controller for command tests.
type fakeCtrl struct {
	models    []client.ModelInfo
	current   string
	setErr    error
	resetErr  error
	status    SessionStatus
	lastSet   [2]string // {convID, modelID}
	resetConv string
	agentCmds []client.CommandInfo
	relayInfo RelayInfo
}

func (c *fakeCtrl) AvailableModels() ([]client.ModelInfo, string) { return c.models, c.current }
func (c *fakeCtrl) SetModelOverride(conv, id string) error {
	c.lastSet = [2]string{conv, id}
	return c.setErr
}
func (c *fakeCtrl) ResetSession(conv string) error      { c.resetConv = conv; return c.resetErr }
func (c *fakeCtrl) StatusFor(string) SessionStatus      { return c.status }
func (c *fakeCtrl) AgentCommands() []client.CommandInfo { return c.agentCmds }
func (c *fakeCtrl) RelayInfo(string) RelayInfo          { return c.relayInfo }

func withCtrl(c Controller) *Broker {
	b := New(newFake())
	b.SetController(c)
	return b
}

// stoppingCtrl is a Controller that ALSO implements TurnStopper, which
// is what turns `!stop` into a recognised command.
type stoppingCtrl struct {
	fakeCtrl
	stopped  string
	stopping bool
}

func (c *stoppingCtrl) StopTurn(convID string) bool {
	c.stopped = convID
	return c.stopping
}

type fakeAuth struct {
	methods []client.AuthMethod
	calls   []call
	err     error
	res     client.AuthResult
}

type call struct {
	method, id, redirect string
	cancel               bool
}

func (f *fakeAuth) AuthMethods() []client.AuthMethod { return f.methods }
func (f *fakeAuth) Authenticate(_ context.Context, methodID, id, redirect string, cancel bool) (client.AuthResult, error) {
	f.calls = append(f.calls, call{methodID, id, redirect, cancel})
	return f.res, f.err
}

func newFake() *fakeAuth {
	return &fakeAuth{
		methods: []client.AuthMethod{
			{ID: "oauth-anthropic", Name: "Anthropic", Type: "agent"},
			{ID: "oauth-github-copilot", Name: "GitHub Copilot", Type: "agent"},
			{ID: "env-openai", Name: "OpenAI key", Type: "env_var"},
		},
	}
}

func TestList_HappyPath(t *testing.T) {
	f := newFake()
	b := New(f)
	out, err := b.Handle(context.Background(), "c1", "/login")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Text, "anthropic") || !strings.Contains(out.Text, "github-copilot") {
		t.Fatalf("listing missing methods: %s", out.Text)
	}
	if strings.Contains(out.Text, "env-openai") || strings.Contains(out.Text, "OPENAI") {
		t.Fatalf("env_var methods leaked into login list: %s", out.Text)
	}
}

func TestList_NoMethods(t *testing.T) {
	b := New(&fakeAuth{})
	out, _ := b.Handle(context.Background(), "c1", "/login")
	if !strings.Contains(out.Text, "No OAuth login") {
		t.Fatalf("expected no-methods text, got %q", out.Text)
	}
}

func TestStart_NeedsRedirectThenComplete(t *testing.T) {
	f := newFake()
	f.res = client.AuthResult{State: "needs_redirect", URL: "https://x/auth"}
	b := New(f)

	out, err := b.Handle(context.Background(), "c1", "/login anthropic")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Text, "https://x/auth") {
		t.Fatalf("URL missing from outcome: %q", out.Text)
	}
	if !b.HasPending("c1") {
		t.Fatal("expected pending login after needs_redirect")
	}

	// Now paste.
	f.res = client.AuthResult{State: "ok"}
	out, err = b.Handle(context.Background(), "c1", "https://localhost/cb?code=abc&state=xyz")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Text, "Authenticated") {
		t.Fatalf("expected auth success, got %q", out.Text)
	}
	if b.HasPending("c1") {
		t.Fatal("pending should be cleared after success")
	}
	if len(f.calls) != 2 {
		t.Fatalf("expected 2 Authenticate calls, got %d", len(f.calls))
	}
	if f.calls[1].redirect != "https://localhost/cb?code=abc&state=xyz" {
		t.Errorf("call 2 redirect = %q", f.calls[1].redirect)
	}
}

func TestStart_CachedCreds(t *testing.T) {
	f := newFake()
	f.res = client.AuthResult{State: "ok"}
	b := New(f)
	out, _ := b.Handle(context.Background(), "c1", "/login anthropic")
	if !strings.Contains(out.Text, "Already authenticated") {
		t.Fatalf("got %q", out.Text)
	}
	if b.HasPending("c1") {
		t.Fatal("no pending expected for cached creds")
	}
}

func TestStart_UnknownProvider(t *testing.T) {
	b := New(newFake())
	out, _ := b.Handle(context.Background(), "c1", "/login bogus")
	if !strings.Contains(out.Text, "unknown provider") {
		t.Fatalf("got %q", out.Text)
	}
}

func TestComplete_RedirectError(t *testing.T) {
	f := newFake()
	f.res = client.AuthResult{State: "needs_redirect", URL: "https://x"}
	b := New(f)
	if _, err := b.Handle(context.Background(), "c1", "/login anthropic"); err != nil {
		t.Fatal(err)
	}

	f.err = errors.New("oauth login failed")
	out, err := b.Handle(context.Background(), "c1", "https://localhost/cb")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Text, "Login failed") {
		t.Fatalf("got %q", out.Text)
	}
	if b.HasPending("c1") {
		t.Fatal("pending should be cleared after failure")
	}
}

func TestCancel_WithPending(t *testing.T) {
	f := newFake()
	f.res = client.AuthResult{State: "needs_redirect", URL: "https://x"}
	b := New(f)
	_, _ = b.Handle(context.Background(), "c1", "/login anthropic")

	f.res = client.AuthResult{State: "cancelled"}
	out, _ := b.Handle(context.Background(), "c1", "/cancel-login")
	if !strings.Contains(out.Text, "cancelled") {
		t.Fatalf("got %q", out.Text)
	}
	if b.HasPending("c1") {
		t.Fatal("pending should be cleared after cancel")
	}
	// Last call must have cancel=true.
	if last := f.calls[len(f.calls)-1]; !last.cancel {
		t.Error("expected cancel call")
	}
}

func TestCancel_WithoutPending(t *testing.T) {
	b := New(newFake())
	out, _ := b.Handle(context.Background(), "c1", "/cancel-login")
	if !strings.Contains(out.Text, "No login") {
		t.Fatalf("got %q", out.Text)
	}
}

func TestNonAuthTurn_PassesThrough(t *testing.T) {
	b := New(newFake())
	out, err := b.Handle(context.Background(), "c1", "hello world")
	if err != nil {
		t.Fatal(err)
	}
	if out != nil {
		t.Fatalf("non-auth turn should return (nil, nil), got %+v", out)
	}
}

func TestPendingCapturesNextTurnAsPaste(t *testing.T) {
	// Once pending, /login command on a *different* provider is treated
	// as the paste? No — only non-/cancel-login text is treated as paste.
	// Verify that a text that doesn't look like a command is the paste.
	f := newFake()
	f.res = client.AuthResult{State: "needs_redirect", URL: "https://x"}
	b := New(f)
	_, _ = b.Handle(context.Background(), "c1", "/login anthropic")

	f.res = client.AuthResult{State: "ok"}
	out, err := b.Handle(context.Background(), "c1", "anything-the-user-pastes")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Text, "Authenticated") {
		t.Fatalf("got %q", out.Text)
	}
	if got := f.calls[len(f.calls)-1].redirect; got != "anything-the-user-pastes" {
		t.Errorf("paste = %q", got)
	}
}

func TestConcurrentLoginAttemptIsRejected(t *testing.T) {
	f := newFake()
	f.res = client.AuthResult{State: "needs_redirect", URL: "https://x"}
	b := New(f)
	_, _ = b.Handle(context.Background(), "c1", "/login anthropic")

	// Different conv: this turn is a new /login command — but for c1 it's
	// pending. Simulate same conv issuing /login again. Per spec: pending
	// captures any text as paste, so /login text is handed through as the
	// paste string. (User can /cancel-login first if they want to switch.)
	got := f.calls
	if len(got) != 1 {
		t.Fatalf("setup: expected 1 call, got %d", len(got))
	}

	out, _ := b.Handle(context.Background(), "c1", "/login github-copilot")
	if out == nil {
		t.Fatal("expected outcome (paste flow), got passthrough")
	}
	// Must have submitted that text as the redirect.
	if last := f.calls[len(f.calls)-1]; last.redirect != "/login github-copilot" {
		t.Errorf("expected paste, got call=%+v", last)
	}
}

func TestMultiConvIsolation(t *testing.T) {
	// Conv A and conv B both /login anthropic. Each must get its own
	// authID; pasting on B must call authenticate with B's id, not A's.
	f := newFake()
	f.res = client.AuthResult{State: "needs_redirect", URL: "https://x", ID: "id-A"}
	b := New(f)
	if _, err := b.Handle(context.Background(), "convA", "/login anthropic"); err != nil {
		t.Fatal(err)
	}
	f.res = client.AuthResult{State: "needs_redirect", URL: "https://x", ID: "id-B"}
	if _, err := b.Handle(context.Background(), "convB", "/login anthropic"); err != nil {
		t.Fatal(err)
	}

	f.res = client.AuthResult{State: "ok"}
	if _, err := b.Handle(context.Background(), "convB", "https://cb?code=paste-B"); err != nil {
		t.Fatal(err)
	}
	last := f.calls[len(f.calls)-1]
	if last.id != "id-B" || last.redirect != "https://cb?code=paste-B" {
		t.Errorf("convB paste used id=%q redirect=%q, want id=id-B redirect=paste-B", last.id, last.redirect)
	}

	// convA still pending.
	if !b.HasPending("convA") {
		t.Error("convA pending should be intact")
	}
	if b.HasPending("convB") {
		t.Error("convB should be cleared")
	}

	if _, err := b.Handle(context.Background(), "convA", "https://cb?code=paste-A"); err != nil {
		t.Fatal(err)
	}
	last = f.calls[len(f.calls)-1]
	if last.id != "id-A" || last.redirect != "https://cb?code=paste-A" {
		t.Errorf("convA paste used id=%q redirect=%q, want id=id-A redirect=paste-A", last.id, last.redirect)
	}
}

func TestPendingPropagatesAuthID(t *testing.T) {
	f := newFake()
	f.res = client.AuthResult{State: "needs_redirect", URL: "https://x", ID: "the-id"}
	b := New(f)
	if _, err := b.Handle(context.Background(), "c1", "/login anthropic"); err != nil {
		t.Fatal(err)
	}
	f.res = client.AuthResult{State: "ok"}
	if _, err := b.Handle(context.Background(), "c1", "https://cb?code=paste"); err != nil {
		t.Fatal(err)
	}
	if got := f.calls[1].id; got != "the-id" {
		t.Errorf("call 2 id = %q, want the-id", got)
	}
}

func TestResolveMethodID_FullID(t *testing.T) {
	b := New(newFake())
	id, err := b.resolveMethodID("oauth-anthropic")
	if err != nil || id != "oauth-anthropic" {
		t.Fatalf("got id=%q err=%v", id, err)
	}
}

// TestBangSigil_EndToEnd verifies the "!" sigil (which survives Poe's
// slash-command interceptor) drives the same flow as "/", and that
// user-facing suggestions use the bang form.
func TestBangSigil_EndToEnd(t *testing.T) {
	f := newFake()
	f.res = client.AuthResult{State: "needs_redirect", URL: "https://x/auth"}
	b := New(f)

	// List via "." sigil must enumerate methods using the "!" display sigil.
	list, _ := b.Handle(context.Background(), "c1", ".login")
	if !strings.Contains(list.Text, "!login anthropic") {
		t.Fatalf("list should suggest the bang sigil, got: %q", list.Text)
	}
	if strings.Contains(list.Text, "/login ") {
		t.Fatalf("list should not suggest the slash sigil, got: %q", list.Text)
	}

	// Start via "!" sigil.
	out, err := b.Handle(context.Background(), "c1", "!login anthropic")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Text, "https://x/auth") || !b.HasPending("c1") {
		t.Fatalf("bang-sigil login did not start: %q pending=%v", out.Text, b.HasPending("c1"))
	}

	// Cancel via "!" sigil.
	cancel, _ := b.Handle(context.Background(), "c1", "!cancel-login")
	if !strings.Contains(cancel.Text, "cancelled") && !strings.Contains(cancel.Text, "Login cancelled") {
		t.Fatalf("bang-sigil cancel failed: %q", cancel.Text)
	}
	if b.HasPending("c1") {
		t.Fatal("expected no pending login after cancel")
	}
}

// TestHandle_SigilNonLogin covers the defensive path: a sigil-prefixed
// message that isn't a login command, with no pending login, is not ours
// (returns nil, nil) so it falls through to the normal prompt path.
func TestHandle_SigilNonLogin(t *testing.T) {
	b := New(newFake())
	out, err := b.Handle(context.Background(), "c1", "!foo bar")
	if err != nil || out != nil {
		t.Fatalf("expected (nil, nil) for non-login sigil command, got out=%v err=%v", out, err)
	}
}

// TestOfferLogin lists loginable providers with the Poe-safe sigil and
// degrades gracefully when the agent advertises none.
func TestOfferLogin(t *testing.T) {
	got := New(newFake()).OfferLogin()
	if !strings.Contains(got, "!login anthropic") || !strings.Contains(got, "!login github-copilot") {
		t.Fatalf("offer missing loginable providers: %q", got)
	}
	if strings.Contains(got, "env-openai") || strings.Contains(got, "/login ") {
		t.Fatalf("offer leaked env method or slash sigil: %q", got)
	}

	none := New(&fakeAuth{}).OfferLogin()
	if !strings.Contains(none, "API key") {
		t.Fatalf("no-methods offer should suggest an env API key, got %q", none)
	}
}

// TestHelp_ListsCommands: !help enumerates the relay commands.
func TestHelp_ListsCommands(t *testing.T) {
	out, err := New(newFake()).Handle(context.Background(), "c1", "!help")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"!help", "!login [provider|cancel]"} {
		if !strings.Contains(out.Text, want) {
			t.Fatalf("help output missing %q: %s", want, out.Text)
		}
	}
	// The consolidated forms replaced these in the listing; they still work.
	for _, gone := range []string{"!cancel-login", "!models", "!relay"} {
		if strings.Contains(out.Text, gone) {
			t.Fatalf("help should not advertise %q: %s", gone, out.Text)
		}
	}
}

// TestHelp_DuringPendingLogin: !help is stateless — it shows help without
// consuming the pending login as a pasted redirect or cancelling it.
func TestHelp_DuringPendingLogin(t *testing.T) {
	f := newFake()
	f.res = client.AuthResult{State: "needs_redirect", URL: "https://x/auth"}
	b := New(f)
	if _, err := b.Handle(context.Background(), "c1", "!login anthropic"); err != nil {
		t.Fatal(err)
	}
	if !b.HasPending("c1") {
		t.Fatal("precondition: expected pending login")
	}
	out, _ := b.Handle(context.Background(), "c1", "!help")
	if !strings.Contains(out.Text, "Available commands") {
		t.Fatalf("expected help during pending, got %q", out.Text)
	}
	if !b.HasPending("c1") {
		t.Fatal("!help must not clear a pending login")
	}
}

func TestIsCommand(t *testing.T) {
	cases := map[string]bool{
		"!help":            true,
		"/help":            true,
		".help":            true,
		"  !help ":         true,
		"!login":           true,
		"!login anthropic": true,
		"!cancel-login":    true,
		"help":             false, // no sigil
		"!helpme":          false,
		"!foo":             false,
		"hello":            false,
	}
	b := New(newFake())
	for in, want := range cases {
		if got := b.IsCommand(in); got != want {
			t.Errorf("IsCommand(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestIsLoginCommand(t *testing.T) {
	cases := map[string]bool{
		"/login":              true,
		"  /login  ":          true,
		"/login anthropic":    true,
		"/logins":             true,
		"/cancel-login":       true,
		"!login":              true,
		"!login anthropic":    true,
		".login":              true,
		".logins":             true,
		"!cancel-login":       true,
		"  !login anthropic ": true,
		"login":               false,
		"hello":               false,
		"/loginanthropic":     false,
		"!loginanthropic":     false,
		"please /login later": false,
		"!logout":             false,
	}
	for in, want := range cases {
		if got := IsLoginCommand(in); got != want {
			t.Errorf("IsLoginCommand(%q) = %v, want %v", in, got, want)
		}
	}
}

func hb(b *Broker, text string) string {
	out, _ := b.Handle(context.Background(), "c1", text)
	if out == nil {
		return ""
	}
	return out.Text
}

func TestStatus(t *testing.T) {
	b := withCtrl(&fakeCtrl{
		status: SessionStatus{
			EffectiveModel: "anthropic/x", OverrideModel: "anthropic/x",
			Thinking: "low", HasSession: true, ModelsAvailable: 7,
			ConvID: "c123", StateDir: "/var/state/convs/c123",
			Where: `#fleet > "hacking"`, TurnRunning: true,
			ContextUsed: 45_000, ContextSize: 200_000, Cost: "0.42 USD", LastActivity: "3m",
		},
		relayInfo: RelayInfo{
			Version: "9.9.9", Uptime: "3h2m1s", AgentCmd: "fir --mode acp",
			ActiveSessions: 4, SessionID: "sess-abc",
			AgentName: "fir", AgentVersion: "1.18.4",
		},
	})
	got := hb(b, "!status")
	// Conversation state...
	for _, w := range []string{"anthropic/x", "low", "7", "active", "!model"} {
		if !strings.Contains(got, w) {
			t.Fatalf("status missing %q: %s", w, got)
		}
	}
	// ...the relay-optional conversation fields, for a relay that
	// gives each conversation its own identity and directory...
	for _, w := range []string{`#fleet > "hacking"`, "c123", "/var/state/convs/c123", "turn running: yes"} {
		if !strings.Contains(got, w) {
			t.Fatalf("status missing conversation field %q: %s", w, got)
		}
	}
	// ...plus the relay info folded in from the former !relay.
	for _, w := range []string{"context: 45.0k / 200.0k tokens (22%)", "cost: 0.42 USD", "last activity: 3m ago"} {
		if !strings.Contains(got, w) {
			t.Fatalf("status missing session stat %q: %s", w, got)
		}
	}
	for _, w := range []string{"agent: `fir 1.18.4`", "agent cmd: `fir --mode acp`", "9.9.9", "3h2m1s", "sess-abc", "active conversations: 4"} {
		if !strings.Contains(got, w) {
			t.Fatalf("status missing relay info %q: %s", w, got)
		}
	}
	// whoami alias + no-session wording + empty relay fields omitted.
	b2 := withCtrl(&fakeCtrl{status: SessionStatus{EffectiveModel: "m", ModelsAvailable: 1}})
	g := hb(b2, "!whoami")
	if !strings.Contains(g, "fresh on next message") {
		t.Fatalf("whoami no-session: %s", g)
	}
	for _, bad := range []string{"relay:", "uptime:", "agent:"} {
		if strings.Contains(g, bad) {
			t.Fatalf("status should omit empty relay field %q:\n%s", bad, g)
		}
	}
	// The relay-optional conversation fields are omitted just as
	// cleanly when the relay has no notion of them — a Poe-shaped
	// controller must not sprout empty "conversation:" lines.
	for _, bad := range []string{"here:", "conversation:", "state dir:", "turn running:", "context:", "cost:", "last activity:", "agent cmd:"} {
		if strings.Contains(g, bad) {
			t.Fatalf("status should omit unset conversation field %q:\n%s", bad, g)
		}
	}
}

func TestModelsCommand(t *testing.T) {
	models := []client.ModelInfo{{ID: "anthropic/opus"}, {ID: "openai/gpt"}, {ID: "anthropic/haiku"}}
	b := withCtrl(&fakeCtrl{models: models, current: "anthropic/opus"})
	all := hb(b, "!models")
	if !strings.Contains(all, "3 models") || !strings.Contains(all, "anthropic/opus") || !strings.Contains(all, "←") {
		t.Fatalf("models list: %s", all)
	}
	filt := hb(b, "!models anthropic")
	if !strings.Contains(filt, "anthropic/opus") || strings.Contains(filt, "openai/gpt") {
		t.Fatalf("models filter: %s", filt)
	}
	if g := hb(b, "!models zzz"); !strings.Contains(g, "none match") {
		t.Fatalf("models no-match: %s", g)
	}
	if g := hb(withCtrl(&fakeCtrl{}), "!models"); !strings.Contains(g, "No models") {
		t.Fatalf("models empty: %s", g)
	}
}

func TestModelsCap(t *testing.T) {
	many := make([]client.ModelInfo, modelsListCap+5)
	for i := range many {
		many[i] = client.ModelInfo{ID: "p/m" + string(rune('a'+i%26)) + string(rune('0'+i/26))}
	}
	g := hb(withCtrl(&fakeCtrl{models: many}), "!models")
	if !strings.Contains(g, "and 5 more") {
		t.Fatalf("expected cap overflow note: %s", g)
	}
}

func TestMatchModels(t *testing.T) {
	all := []client.ModelInfo{{ID: "anthropic/claude-opus-4-5"}, {ID: "anthropic/claude-sonnet-4-5"}, {ID: "openai/GPT-5-OPUS"}}
	// An empty filter matches everything, in the agent's own order.
	if got := MatchModels(all, ""); len(got) != 3 || got[0].ID != all[0].ID {
		t.Fatalf("empty filter = %v, want all three in order", got)
	}
	// Fuzzy, case-insensitive, ranked (tie → shorter id first).
	got := MatchModels(all, "OpUs")
	if len(got) != 2 || got[0].ID != "openai/GPT-5-OPUS" || got[1].ID != "anthropic/claude-opus-4-5" {
		t.Fatalf("opus filter = %v, want both opus ids ranked", got)
	}
	// Nothing resolves fuzzily → plain substring fallback.
	if got := MatchModels(all, "c/cl"); len(got) != 2 {
		t.Fatalf("substring fallback = %v, want the two anthropic ids", got)
	}
	// Surrounding whitespace is not part of the filter.
	if got := MatchModels(all, "  sonnet "); len(got) != 1 || got[0].ID != "anthropic/claude-sonnet-4-5" {
		t.Fatalf("padded filter = %v, want the one sonnet", got)
	}
	// No match is an empty slice, never nil-vs-alias confusion.
	if got := MatchModels(all, "gemini"); len(got) != 0 {
		t.Fatalf("unmatched filter = %v, want none", got)
	}
	// Never an alias of the input: a caller may sort or truncate it.
	if got := MatchModels(all, ""); &got[0] == &all[0] {
		t.Fatal("MatchModels aliased its input slice")
	}
}

// Regression: the top fuzzy tier used to be the WHOLE result, so
// "sakana" over a big list named one model and hid the rest.
func TestMatchModelsLargeList(t *testing.T) {
	var all []client.ModelInfo
	for i := 0; i < 1500; i++ {
		all = append(all, client.ModelInfo{ID: fmt.Sprintf("prov%d/model-%d", i%40, i)})
	}
	want := []string{"sakana/fugu", "sakana/fugu-ultra", "openrouter/sakana/fugu-ultra",
		"openrouter/sakana/fugu-max", "openrouter/sakana/sakana-namazu"}
	for i, id := range want {
		all = append(all[:i*300], append([]client.ModelInfo{{ID: id}}, all[i*300:]...)...)
	}
	all = append(all, client.ModelInfo{ID: "x/koi", Name: "Sakana Koi"})
	got := map[string]bool{}
	for _, m := range MatchModels(all, "SAKANA") {
		got[m.ID] = true
	}
	for _, id := range append(want, "x/koi") {
		if !got[id] {
			t.Errorf("sakana filter misses %s", id)
		}
	}
	if len(got) != len(want)+1 {
		t.Errorf("sakana filter = %d models, want %d", len(got), len(want)+1)
	}
	if n := len(MatchModels(all, "fugu")); n != 4 {
		t.Errorf("fugu filter = %d models, want 4", n)
	}
}

func TestModelCommand(t *testing.T) {
	models := []client.ModelInfo{{ID: "p/m"}, {ID: "p/other"}, {ID: "q/m"}}
	c := &fakeCtrl{models: models, current: "p/m", status: SessionStatus{EffectiveModel: "p/m"}}
	b := withCtrl(c)
	// no arg → full listing (the old !models behaviour)
	g := hb(b, "!model")
	if !strings.Contains(g, "3 models available") || !strings.Contains(g, "p/other") {
		t.Fatalf("model no-arg should list: %s", g)
	}
	// exact id → switch
	if g := hb(b, "!model q/m"); !strings.Contains(g, "✅") || c.lastSet != [2]string{"c1", "q/m"} {
		t.Fatalf("model set: %s last=%v", g, c.lastSet)
	}
	// non-id arg → filter listing, no switch
	c.lastSet = [2]string{}
	g = hb(b, "!model p/")
	if !strings.Contains(g, "p/m") || !strings.Contains(g, "p/other") || strings.Contains(g, "q/m") {
		t.Fatalf("model filter: %s", g)
	}
	if c.lastSet != [2]string{} {
		t.Fatalf("filter must not switch model, got %v", c.lastSet)
	}
	// a fuzzy query with one best candidate switches, echoing the full id
	g = hb(b, "!m oth")
	if !strings.Contains(g, "`oth` → `p/other`") || !strings.Contains(g, "✅") || c.lastSet != [2]string{"c1", "p/other"} {
		t.Fatalf("unique fuzzy match must switch: %s last=%v", g, c.lastSet)
	}
	c.lastSet = [2]string{}
	// ambiguous fuzzy query (same model, two providers) lists, no switch
	g = hb(b, "!model m")
	if !strings.Contains(g, "p/m") || !strings.Contains(g, "q/m") || strings.Contains(g, "✅") || c.lastSet != [2]string{} {
		t.Fatalf("ambiguous must list: %s last=%v", g, c.lastSet)
	}
	// no match → none-match hint
	if g := hb(b, "!model zzz"); !strings.Contains(g, "none match") {
		t.Fatalf("model no-match: %s", g)
	}
	// error from controller on an exact-id switch
	c.setErr = errors.New("unknown model \"p/m\"")
	if g := hb(b, "!model p/m"); !strings.Contains(g, "❌") || !strings.Contains(g, "unknown model") {
		t.Fatalf("model err: %s", g)
	}
}

func TestResetCommand(t *testing.T) {
	c := &fakeCtrl{}
	if g := hb(withCtrl(c), "!new"); !strings.Contains(g, "Fresh session") || c.resetConv != "c1" {
		t.Fatalf("new: %s conv=%s", g, c.resetConv)
	}
	c2 := &fakeCtrl{resetErr: errors.New("busy")}
	if g := hb(withCtrl(c2), "!reset"); !strings.Contains(g, "busy") {
		t.Fatalf("reset err: %s", g)
	}
}

func TestSessionCommands_NoController(t *testing.T) {
	b := New(newFake()) // no SetController
	for _, cmd := range []string{"!status", "!models", "!model x", "!new"} {
		if g := hb(b, cmd); !strings.Contains(g, "unavailable") {
			t.Fatalf("%s without controller: %s", cmd, g)
		}
	}
}

func TestHelp_DynamicWithController(t *testing.T) {
	withCmds := hb(withCtrl(&fakeCtrl{}), "!help")
	for _, w := range []string{"!status", "!model [filter|id]", "!new", "!login [provider|cancel]"} {
		if !strings.Contains(withCmds, w) {
			t.Fatalf("help (ctrl) missing %q: %s", w, withCmds)
		}
	}
	// Consolidated-away spellings must not be advertised.
	for _, w := range []string{"!models", "!relay", "!cancel-login"} {
		if strings.Contains(withCmds, w) {
			t.Fatalf("help (ctrl) should not list %q: %s", w, withCmds)
		}
	}
	noCmds := hb(New(newFake()), "!help")
	if strings.Contains(noCmds, "!status") || strings.Contains(noCmds, "!model") {
		t.Fatalf("help (no ctrl) should omit session cmds: %s", noCmds)
	}
	if !strings.Contains(noCmds, "!login") {
		t.Fatalf("help (no ctrl) should still list login: %s", noCmds)
	}
}

func TestIsCommand_SessionVerbs(t *testing.T) {
	b := withCtrl(&fakeCtrl{})
	for _, c := range []string{"!status", "!whoami", "!models", "!models foo", "!model", "!model x", "!new", "!reset", ".status"} {
		if !b.IsCommand(c) {
			t.Errorf("IsCommand(%q) = false, want true", c)
		}
	}
	for _, c := range []string{"!statusx", "!modelss", "status", "!newish"} {
		if b.IsCommand(c) {
			t.Errorf("IsCommand(%q) = true, want false", c)
		}
	}
	// A Controller with no TurnStopper does not recognise !stop, so the
	// text reaches the agent as ordinary prose.
	if b.IsCommand("!stop") {
		t.Error("!stop is a command without a TurnStopper")
	}
	if !withCtrl(&stoppingCtrl{}).IsCommand("!stop") {
		t.Error("!stop is not a command with a TurnStopper")
	}
}

func TestPassthrough(t *testing.T) {
	c := &fakeCtrl{agentCmds: []client.CommandInfo{{Name: "reload", Description: "Reload"}, {Name: "share"}}}
	b := withCtrl(c)

	if r, ok := b.Passthrough("!reload"); !ok || r != "/reload" {
		t.Fatalf("reload: %q %v", r, ok)
	}
	// logout: allowlisted + advertised → forwarded to fir's /logout
	c.agentCmds = []client.CommandInfo{{Name: "logout", Description: "Log out"}}
	if r, ok := b.Passthrough("!logout"); !ok || r != "/logout" {
		t.Fatalf("logout: %q %v", r, ok)
	}
	if r, ok := b.Passthrough("!logout all"); !ok || r != "/logout all" {
		t.Fatalf("logout args: %q %v", r, ok)
	}
	// mcp: allowlisted + advertised -> forwarded to fir /mcp (incl. args)
	c.agentCmds = []client.CommandInfo{{Name: "mcp", Description: "MCP servers"}}
	if r, ok := b.Passthrough("!mcp"); !ok || r != "/mcp" {
		t.Fatalf("mcp: %q %v", r, ok)
	}
	if r, ok := b.Passthrough("!mcp reload"); !ok || r != "/mcp reload" {
		t.Fatalf("mcp reload: %q %v", r, ok)
	}
	// skills: allowlisted + advertised (fir's ACP mode has advertised
	// /skills since v0.26.0) -> forwarded.
	c.agentCmds = []client.CommandInfo{{Name: "skills", Description: "List skills"}}
	if r, ok := b.Passthrough("!skills"); !ok || r != "/skills" {
		t.Fatalf("skills: %q %v", r, ok)
	}
	// Deliberately denied even when the agent advertises them: resume and
	// continue would desync the relay's conv→session mapping.
	c.agentCmds = []client.CommandInfo{
		{Name: "resume"}, {Name: "continue"}, {Name: "name"}, {Name: "share"}, {Name: "export"},
	}
	for _, cmd := range []string{"!resume", "!continue x", "!name foo", "!export"} {
		if _, ok := b.Passthrough(cmd); ok {
			t.Fatalf("%s must not be passed through", cmd)
		}
	}
	c.agentCmds = []client.CommandInfo{{Name: "reload", Description: "Reload"}, {Name: "share"}}
	// allowlisted but agent does NOT advertise it
	if _, ok := b.Passthrough("!compact"); ok {
		t.Fatal("compact not advertised → false")
	}
	// advertised but not allowlisted
	if _, ok := b.Passthrough("!share"); ok {
		t.Fatal("share not allowlisted → false")
	}
	// no sigil
	if _, ok := b.Passthrough("reload"); ok {
		t.Fatal("no sigil → false")
	}
	// empty body
	if _, ok := b.Passthrough("!"); ok {
		t.Fatal("empty body → false")
	}
	// args preserved
	c.agentCmds = []client.CommandInfo{{Name: "session"}}
	if r, ok := b.Passthrough("!session foo"); !ok || r != "/session foo" {
		t.Fatalf("session args: %q %v", r, ok)
	}
	// nil controller
	if _, ok := New(newFake()).Passthrough("!reload"); ok {
		t.Fatal("nil ctrl → false")
	}
}

func TestHelp_ListsAgentCommands(t *testing.T) {
	b := withCtrl(&fakeCtrl{agentCmds: []client.CommandInfo{{Name: "reload", Description: "Reload exts"}, {Name: "share"}}})
	g := hb(b, "!help")
	if !strings.Contains(g, "Agent commands") || !strings.Contains(g, "!reload") || !strings.Contains(g, "Reload exts") {
		t.Fatalf("help should list allowlisted agent cmds: %s", g)
	}
	if strings.Contains(g, "!share") {
		t.Fatalf("non-allowlisted agent cmd leaked: %s", g)
	}
}

// TestRelayAlias: !relay / !bot are undocumented aliases for !status
// (which now renders the relay block too).
func TestRelayAlias(t *testing.T) {
	// No controller wired -> unavailable.
	bNo := New(newFake())
	if out, err := bNo.Handle(context.Background(), "c", "!relay"); err != nil || out == nil ||
		!strings.Contains(out.Text, "unavailable") {
		t.Fatalf("nil-ctrl relay: out=%+v err=%v", out, err)
	}

	// Fully populated info, including a live session id and override model.
	b := withCtrl(&fakeCtrl{
		status: SessionStatus{EffectiveModel: "opus", HasSession: true, ModelsAvailable: 7},
		relayInfo: RelayInfo{
			Version:         "9.9.9",
			Uptime:          "3h2m1s",
			AgentCmd:        "fir --mode acp",
			ModelsAvailable: 7,
			ActiveSessions:  4,
			SessionID:       "sess-abc",
			EffectiveModel:  "opus",
		},
	})
	out, err := b.Handle(context.Background(), "c", "!relay")
	if err != nil || out == nil {
		t.Fatalf("relay: out=%+v err=%v", out, err)
	}
	for _, want := range []string{"**Status**", "9.9.9", "3h2m1s", "fir --mode acp",
		"opus", "models available: 7", "active conversations: 4", "sess-abc"} {
		if !strings.Contains(out.Text, want) {
			t.Fatalf("relay output missing %q:\n%s", want, out.Text)
		}
	}

	// !bot alias + empty optional fields + no session -> fresh-session line.
	b2 := withCtrl(&fakeCtrl{relayInfo: RelayInfo{ModelsAvailable: 1}})
	out2, err := b2.Handle(context.Background(), "c", "!bot")
	if err != nil || out2 == nil {
		t.Fatalf("bot: out=%+v err=%v", out2, err)
	}
	if !strings.Contains(out2.Text, "none yet") {
		t.Fatalf("bot output missing fresh-session line:\n%s", out2.Text)
	}
	for _, bad := range []string{"relay:", "uptime:", "agent:"} {
		if strings.Contains(out2.Text, bad) {
			t.Fatalf("bot output should omit empty field %q:\n%s", bad, out2.Text)
		}
	}

	// IsCommand recognises both sigil spellings.
	for _, c := range []string{"!relay", "/relay", ".bot", "!bot"} {
		if !b.IsCommand(c) {
			t.Fatalf("IsCommand(%q) = false, want true", c)
		}
	}

	// help must not advertise the alias.
	if h := b.help(); strings.Contains(h.Text, "relay`") {
		t.Fatalf("help should not list !relay:\n%s", h.Text)
	}
}

// TestLoginCancel: `!login cancel` is the documented spelling for
// aborting an in-flight login; `!cancel-login` remains as an alias.
func TestLoginCancel(t *testing.T) {
	// With a pending login.
	f := newFake()
	f.res = client.AuthResult{State: "needs_redirect", URL: "https://x"}
	b := New(f)
	_, _ = b.Handle(context.Background(), "c1", "!login anthropic")
	if !b.HasPending("c1") {
		t.Fatal("precondition: expected pending login")
	}
	f.res = client.AuthResult{State: "cancelled"}
	out, _ := b.Handle(context.Background(), "c1", "!login cancel")
	if !strings.Contains(out.Text, "cancelled") {
		t.Fatalf("login cancel: %q", out.Text)
	}
	if b.HasPending("c1") {
		t.Fatal("pending should be cleared after !login cancel")
	}
	if last := f.calls[len(f.calls)-1]; !last.cancel {
		t.Error("expected cancel call to the agent")
	}

	// Without a pending login (extra whitespace tolerated).
	if g := hb(New(newFake()), "!login  cancel"); !strings.Contains(g, "No login in progress") {
		t.Fatalf("login cancel without pending: %q", g)
	}

	// Recognised as a command / login command.
	for _, c := range []string{"!login cancel", "/login cancel", ".login cancel"} {
		if !b.IsCommand(c) || !IsLoginCommand(c) {
			t.Fatalf("%q should be a login command", c)
		}
	}
}

// TestStop covers the `!stop` capability in all three of its states:
// unavailable (no Controller), present-but-idle, and present-and-running.
func TestStop(t *testing.T) {
	// Interrupted something.
	c := &stoppingCtrl{stopping: true}
	b := withCtrl(c)
	out, err := b.Handle(context.Background(), "conv-7", "!stop")
	if err != nil || out == nil {
		t.Fatalf("stop: out=%+v err=%v", out, err)
	}
	if !strings.Contains(out.Text, "Interrupted") {
		t.Fatalf("stop: %q", out.Text)
	}
	if c.stopped != "conv-7" {
		t.Fatalf("StopTurn got convID %q, want conv-7", c.stopped)
	}

	// Nothing running: a clear message, not a lie about having stopped.
	idle := withCtrl(&stoppingCtrl{stopping: false})
	if g := hb(idle, "!stop"); !strings.Contains(g, "Nothing is running") {
		t.Fatalf("idle stop: %q", g)
	}

	// Every accepted sigil reaches it.
	for _, spelling := range []string{"/stop", ".stop", "!STOP"} {
		if g := hb(withCtrl(&stoppingCtrl{stopping: true}), spelling); !strings.Contains(g, "Interrupted") {
			t.Fatalf("%s: %q", spelling, g)
		}
	}

	// help advertises it only where it works.
	if h := withCtrl(&stoppingCtrl{}).help(); !strings.Contains(h.Text, "!stop") {
		t.Fatalf("help should list !stop with a TurnStopper: %s", h.Text)
	}
	if h := withCtrl(&fakeCtrl{}).help(); strings.Contains(h.Text, "!stop") {
		t.Fatalf("help must not list !stop without a TurnStopper: %s", h.Text)
	}

	// `cancel` is NOT an alias: it belongs to the login family, and a
	// word that sometimes aborts a login and sometimes kills a turn is
	// the worst ambiguity in the command a user reaches for in a panic.
	stop := withCtrl(&stoppingCtrl{stopping: true})
	if g := hb(stop, "!cancel-login"); strings.Contains(g, "Interrupted") {
		t.Fatalf("!cancel-login must not stop a turn: %q", g)
	}
	if g := hb(stop, "!login cancel"); strings.Contains(g, "Interrupted") {
		t.Fatalf("!login cancel must not stop a turn: %q", g)
	}

	// Unreachable via Handle, but the guard is real: a Broker with no
	// Controller at all.
	if got := New(newFake()).stop(context.Background(), "c"); !strings.Contains(got.Text, "unavailable") {
		t.Fatalf("stop without a controller: %q", got.Text)
	}
}

// TestCommandNamesAreCaseInsensitive: a phone keyboard capitalises the
// first letter of a message by default, so a case-sensitive command
// name fails silently for exactly the users most likely to be typing
// one-handed.
func TestCommandNamesAreCaseInsensitive(t *testing.T) {
	b := withCtrl(&fakeCtrl{models: []client.ModelInfo{{ID: "anthropic/Opus-4"}}})
	for _, spelling := range []string{"!New", "!NEW", "!ReSeT", "!Status", "!HELP", "!Model"} {
		if !b.IsCommand(spelling) {
			t.Errorf("IsCommand(%q) = false", spelling)
		}
	}
	if !IsLoginCommand("!LOGIN") {
		t.Error("IsLoginCommand(!LOGIN) = false")
	}
	// The ARGUMENT keeps its case: a model id is a literal the agent
	// must match, so folding it would break the one command taking one.
	c := &fakeCtrl{models: []client.ModelInfo{{ID: "anthropic/Opus-4"}}}
	if g := hb(withCtrl(c), "!MODEL anthropic/Opus-4"); !strings.Contains(g, "Model set to") {
		t.Fatalf("mixed-case id should switch: %q", g)
	}
	if c.lastSet[1] != "anthropic/Opus-4" {
		t.Fatalf("argument was case-folded: %q", c.lastSet[1])
	}
}

// TestStripSigil covers the exported helper relays use to build a
// surface-specific pre-filter ahead of the broker.
func TestStripSigil(t *testing.T) {
	cases := []struct {
		in   string
		body string
		ok   bool
	}{
		{"!new", "new", true},
		{"/me waves", "me waves", true},
		{".status", "status", true},
		{"  !new  ", "new", true},
		{"hello", "hello", false},
		{"", "", false},
	}
	for _, c := range cases {
		body, ok := StripSigil(c.in)
		if body != c.body || ok != c.ok {
			t.Errorf("StripSigil(%q) = %q, %v; want %q, %v", c.in, body, ok, c.body, c.ok)
		}
	}
}

func TestStatusContextWithoutSize(t *testing.T) {
	b := withCtrl(&fakeCtrl{status: SessionStatus{EffectiveModel: "m", ContextUsed: 950}})
	if g := hb(b, "!status"); !strings.Contains(g, "- context: 950 tokens\n") {
		t.Fatalf("context without size: %s", g)
	}
}

func TestFormatTokens(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1.0k", 12_345: "12.3k", 1_250_000: "1.2M"} {
		if got := FormatTokens(n); got != want {
			t.Fatalf("FormatTokens(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestHelp_AddHelp(t *testing.T) {
	b := New(newFake())
	b.AddHelp("- `!update` — extra\n")
	out, _ := b.Handle(context.Background(), "c1", "!help")
	if !strings.Contains(out.Text, "- `!update` — extra\n") {
		t.Fatalf("missing extra help: %s", out.Text)
	}
}

func TestStart_ProviderPrefixAlias(t *testing.T) {
	f := newFake()
	f.res = client.AuthResult{State: "ok"}
	b := New(f)
	b.Handle(context.Background(), "c1", "!login ANTH")
	if len(f.calls) != 1 || f.calls[0].method != "oauth-anthropic" {
		t.Fatalf("calls %+v", f.calls)
	}
}

func TestStart_ProviderPrefixAmbiguous(t *testing.T) {
	f := newFake()
	f.methods = append(f.methods, client.AuthMethod{ID: "oauth-openai", Type: "agent"},
		client.AuthMethod{ID: "oauth-openrouter", Type: "agent"})
	b := New(f)
	out, _ := b.Handle(context.Background(), "c1", "!login open")
	if len(f.calls) != 0 || !strings.Contains(out.Text, "ambiguous provider") ||
		!strings.Contains(out.Text, "openai, openrouter") {
		t.Fatalf("got %q calls %+v", out.Text, f.calls)
	}
}
