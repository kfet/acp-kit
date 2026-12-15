package client

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

func TestParseCapsSessionOptions(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"agentCapabilities":{"sessionCapabilities":{"options":{}}}}`:   true,
		`{"agentCapabilities":{"sessionCapabilities":{"options":null}}}`: false,
		`{"agentCapabilities":{"sessionCapabilities":{}}}`:               false,
	} {
		if got := parseCaps(json.RawMessage(raw)).SessionOptions; got != want {
			t.Errorf("%s: SessionOptions = %v, want %v", raw, got, want)
		}
	}
}

// optionsAgent is a fake agent for session/options. models nil answers
// with no model option; fail answers with an error.
type optionsAgent struct {
	caps   map[string]any
	models []string
	fail   bool
	load   bool

	mu      sync.Mutex
	reqs    []acp.UnstableSessionOptionsRequest
	created int
	setup   []json.RawMessage // params.configOptions of session/new and session/resume
}

func (f *optionsAgent) noteSetup(params json.RawMessage) {
	var p struct {
		ConfigOptions json.RawMessage `json:"configOptions"`
	}
	_ = json.Unmarshal(params, &p)
	f.mu.Lock()
	f.setup = append(f.setup, p.ConfigOptions)
	f.mu.Unlock()
}

func (f *optionsAgent) configOptions() []any {
	if f.models == nil {
		return []any{}
	}
	opts := make([]any, 0, len(f.models))
	for _, m := range f.models {
		opts = append(opts, map[string]any{"value": m, "name": m})
	}
	return []any{map[string]any{
		"type": "select", "id": "model", "name": "Model", "category": "model",
		"currentValue": f.models[0], "options": opts,
	}}
}

func (f *optionsAgent) handle(_ context.Context, method string, params json.RawMessage) (any, *acp.RequestError) {
	switch method {
	case acp.AgentMethodInitialize:
		return map[string]any{"protocolVersion": acp.ProtocolVersionNumber, "agentCapabilities": map[string]any{"loadSession": f.load, "sessionCapabilities": f.caps}}, nil
	case acp.AgentMethodSessionResume:
		f.noteSetup(params)
		return map[string]any{}, nil
	case acp.AgentMethodSessionNew:
		f.noteSetup(params)
		f.mu.Lock()
		f.created++
		f.mu.Unlock()
		return map[string]any{"sessionId": "s1", "configOptions": []any{map[string]any{
			"type": "select", "id": "model", "name": "Model", "category": "model",
			"currentValue": "fallback/m", "options": []any{map[string]any{"value": "fallback/m", "name": "m"}},
		}}}, nil
	case acp.AgentMethodSessionOptions:
		var p acp.UnstableSessionOptionsRequest
		_ = json.Unmarshal(params, &p)
		f.mu.Lock()
		f.reqs = append(f.reqs, p)
		f.mu.Unlock()
		if f.fail {
			return nil, acp.NewInternalError(map[string]any{"error": "boom"})
		}
		return map[string]any{"configOptions": f.configOptions()}, nil
	}
	return nil, acp.NewMethodNotFound(method)
}

func (f *optionsAgent) snapshot() ([]acp.UnstableSessionOptionsRequest, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]acp.UnstableSessionOptionsRequest(nil), f.reqs...), f.created
}

var (
	optionsCap       = map[string]any{"options": map[string]any{}}
	optionsResumeCap = map[string]any{"options": map[string]any{}, "resume": map[string]any{}}
)

func TestSessionOptionsSessionIDNeedsRestore(t *testing.T) {
	ctx := context.Background()
	f := &optionsAgent{caps: optionsCap, models: []string{"p/a"}}
	pc := startPaired(t, Config{Command: []string{"x"}}, f.handle)
	if _, err := pc.agent.SessionOptions(ctx, "/cwd", "s1"); !errors.Is(err, ErrOptionsSessionUnsupported) {
		t.Fatalf("err = %v", err)
	}
	if reqs, _ := f.snapshot(); len(reqs) != 0 {
		t.Fatalf("sent %d requests", len(reqs))
	}

	fl := &optionsAgent{caps: optionsCap, models: []string{"p/a"}, load: true}
	pl := startPaired(t, Config{Command: []string{"x"}}, fl.handle)
	sid, err := pl.agent.NewSession(ctx, "/cwd", &recSink{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pl.agent.SessionOptions(ctx, "/cwd", sid); err != nil {
		t.Fatalf("loadSession agent: %v", err)
	}
}

func TestSessionOptionsUnsupported(t *testing.T) {
	f := &optionsAgent{caps: map[string]any{}, models: []string{"p/a"}}
	pc := startPaired(t, Config{Command: []string{"x"}}, f.handle)
	if _, err := pc.agent.SessionOptions(context.Background(), "/cwd", ""); !errors.Is(err, ErrOptionsUnsupported) {
		t.Fatalf("err = %v", err)
	}
	if reqs, _ := f.snapshot(); len(reqs) != 0 {
		t.Fatalf("sent %d requests without capability", len(reqs))
	}
}

func TestSessionOptions(t *testing.T) {
	ctx := context.Background()
	f := &optionsAgent{caps: optionsResumeCap, models: []string{"p/a", "p/b"}}
	pc := startPaired(t, Config{Command: []string{"x"}}, f.handle)
	a := pc.agent
	opts, err := a.SessionOptions(ctx, "/cwd", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(opts) != 1 || opts[0].Select == nil || opts[0].Select.Id != "model" {
		t.Fatalf("opts = %+v", opts)
	}
	models, cur := a.Models()
	if len(models) != 2 || cur != "p/a" {
		t.Fatalf("Models() = %+v, %q", models, cur)
	}
	if _, ok := a.CurrentModel("s1"); ok {
		t.Fatal("session/options must not record a session model")
	}

	sid, err := a.NewSession(ctx, "/cwd", &recSink{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SessionOptions(ctx, "/cwd", sid); err != nil {
		t.Fatal(err)
	}
	reqs, _ := f.snapshot()
	if len(reqs) != 2 || reqs[0].SessionId != nil || reqs[0].Cwd != "/cwd" || reqs[1].SessionId == nil || *reqs[1].SessionId != sid {
		t.Fatalf("reqs = %+v", reqs)
	}

	f.fail = true
	if _, err := a.SessionOptions(ctx, "/cwd", ""); err == nil {
		t.Fatal("want error")
	}
}

func TestSessionOptionsDeadAgent(t *testing.T) {
	f := &optionsAgent{caps: optionsResumeCap, models: []string{"p/a"}}
	pc := startPaired(t, Config{Command: []string{"x"}}, f.handle)
	a := pc.agent
	done := make(chan struct{})
	close(done)
	a.mu.Lock()
	a.cur = &gen{done: done, err: ErrAgentClosed}
	a.mu.Unlock()
	for _, sid := range []acp.SessionId{"", "s1"} {
		if _, err := a.SessionOptions(context.Background(), "/cwd", sid); !errors.Is(err, ErrAgentDied) {
			t.Fatalf("sid %q: err = %v", sid, err)
		}
	}
}

func TestProbeModelsUsesSessionOptions(t *testing.T) {
	f := &optionsAgent{caps: optionsCap, models: []string{"p/a"}}
	pc := startPaired(t, Config{Command: []string{"x"}}, f.handle)
	if err := pc.agent.ProbeModels(context.Background()); err != nil {
		t.Fatal(err)
	}
	reqs, created := f.snapshot()
	if len(reqs) != 1 || created != 0 {
		t.Fatalf("options calls = %d, sessions created = %d", len(reqs), created)
	}
	if !filepath.IsAbs(reqs[0].Cwd) {
		t.Fatalf("probe cwd %q not absolute", reqs[0].Cwd)
	}
	if _, cur := pc.agent.Models(); cur != "p/a" {
		t.Fatalf("current = %q", cur)
	}
}

func TestProbeModelsFallsBackToSession(t *testing.T) {
	for name, f := range map[string]*optionsAgent{
		"no model option": {caps: optionsCap},
		"options error":   {caps: optionsCap, models: []string{"p/a"}, fail: true},
		"no capability":   {caps: map[string]any{}, models: []string{"p/a"}},
	} {
		t.Run(name, func(t *testing.T) {
			pc := startPaired(t, Config{Command: []string{"x"}}, f.handle)
			if err := pc.agent.ProbeModels(context.Background()); err != nil {
				t.Fatal(err)
			}
			if _, created := f.snapshot(); created != 1 {
				t.Fatalf("sessions created = %d, want 1", created)
			}
			if _, cur := pc.agent.Models(); cur != "fallback/m" {
				t.Fatalf("current = %q", cur)
			}
		})
	}
}

func TestWithConfigValues(t *testing.T) {
	vals := []ConfigValue{{"model", "p/b"}, {"thinking", "high"}, {"", "x"}, {"model", "p/c"}}
	const want = `[{"configId":"model","value":"p/c"},{"configId":"thinking","value":"high"}]`
	for name, tc := range map[string]struct {
		caps map[string]any
		want string
	}{
		"capability":    {optionsResumeCap, want},
		"no capability": {map[string]any{"resume": map[string]any{}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := &optionsAgent{caps: tc.caps}
			pc := startPaired(t, Config{Command: []string{"x"}}, f.handle)
			a := pc.agent
			ctx := WithConfigValues(context.Background(), vals...)
			sid, err := a.NewSession(ctx, "/cwd", &recSink{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := a.ResumeSession(ctx, "/cwd", sid, &recSink{}); err != nil {
				t.Fatal(err)
			}
			if _, err := a.NewSession(context.Background(), "/cwd", &recSink{}, nil); err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			got := append([]json.RawMessage(nil), f.setup...)
			f.mu.Unlock()
			if len(got) != 3 || string(got[0]) != tc.want || string(got[1]) != tc.want || len(got[2]) != 0 {
				t.Fatalf("configOptions sent = %q, want %q twice then none", got, tc.want)
			}
		})
	}
}

func TestWithConfigValuesEmpty(t *testing.T) {
	caps := Caps{SessionOptions: true}
	for _, ctx := range []context.Context{
		WithConfigValues(context.Background()),
		WithConfigValues(context.Background(), ConfigValue{Value: "x"}),
	} {
		if got := initialConfig(ctx, caps); len(got) != 0 {
			t.Fatalf("got %+v", got)
		}
	}
}

func TestProbeModelsIgnoresConfigValues(t *testing.T) {
	f := &optionsAgent{caps: optionsCap}
	pc := startPaired(t, Config{Command: []string{"x"}}, f.handle)
	ctx := WithConfigValues(context.Background(), ConfigValue{"model", "p/b"})
	if err := pc.agent.ProbeModels(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.created != 1 || len(f.setup) != 1 || len(f.setup[0]) != 0 {
		t.Fatalf("created %d, configOptions %q", f.created, f.setup)
	}
}
