package command

import (
	"errors"
	"strings"
	"testing"
)

func TestSelectModelID(t *testing.T) {
	all := ids(
		"anthropic/claude-opus-5-6", "anthropic/claude-opus-5", "anthropic/claude-opus-5-10",
		"anthropic/claude-opus-4-5-20251101", "anthropic/claude-opus-6-fast", "anthropic/claude-3-opus",
		"anthropic/claude-sonnet-5-6",
		"openrouter/anthropic/claude-opus-5.6", "openrouter/anthropic/claude-opus-5.5",
		"openrouter/anthropic/claude-opus-5.7:batch", "openrouter/anthropic/claude-opus-5.8:batch",
		"openrouter/~anthropic/claude-opus-latest",
		"openai-codex/gpt-5.5", "openai/gpt-5.4", "openai/gpt-5-2025-08-07", "openai/gpt-4-0613",
		"zz-a/m-1", "zz-b/m-1", "zz-c/m-1", "odd/latest", "anthropic/claude-opus-",
	)
	for sel, want := range map[string]string{
		"anthropic/claude-opus-5":                  "anthropic/claude-opus-5",
		"anthropic/claude-opus-*":                  "anthropic/claude-opus-5-10",
		"Anthropic/Claude-Opus-*":                  "anthropic/claude-opus-5-10",
		"anthropic/claude-opus-5-*":                "anthropic/claude-opus-5-10",
		"anthropic/claude-opus-*-fast":             "anthropic/claude-opus-6-fast",
		"openrouter/anthropic/claude-opus-*":       "openrouter/anthropic/claude-opus-5.6",
		"openrouter/anthropic/claude-opus-*:batch": "openrouter/anthropic/claude-opus-5.8:batch",
		"openai/gpt-*":                             "openai/gpt-5.4",
		"openrouter/~anthropic/claude-opus-latest": "openrouter/~anthropic/claude-opus-latest",
		"odd/latest":                               "odd/latest",

		"anth/opus/latest":                        "anthropic/claude-opus-5-10",
		"anthropic/claude-opus/LATEST":            "anthropic/claude-opus-5-10",
		"openrouter/anthropic/claude-opus/latest": "openrouter/anthropic/claude-opus-5.6",
		// An exact provider wins over one that only starts with it.
		"openai/gpt/latest": "openai/gpt-5.4",
	} {
		if got, err := SelectModelID(all, sel); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", sel, got, err, want)
		}
	}
	for _, sel := range []string{
		"anthropic/claude-haiku-*", "anthropic/*", "anthropic/claude-*-*", "*",
		"anthropic/pus/latest", "opus/latest", "/opus/latest", "anthropic//latest",
		"zz/m/latest", "nobody/opus/latest",
	} {
		if got, err := SelectModelID(all, sel); !errors.Is(err, ErrNoModelMatch) {
			t.Errorf("%s = %q, %v; want no match", sel, got, err)
		}
	}
	if _, err := SelectModelID(nil, "a/b-*"); !errors.Is(err, ErrModelsUnknown) {
		t.Errorf("empty list: %v", err)
	}
}

func TestModelCommandSelector(t *testing.T) {
	c := &fakeCtrl{models: ids("anthropic/claude-opus-5-5", "anthropic/claude-opus-5-6")}
	b := withCtrl(c)
	if o := b.model("c", "anthropic/claude-opus-*"); !strings.Contains(o.Text, "follows `anthropic/claude-opus-*` — now `anthropic/claude-opus-5-6`") {
		t.Errorf("switch: %s", o.Text)
	}
	if o := b.model("c", "anthropic/claude-haiku-*"); !strings.Contains(o.Text, "❌ no available model matches") {
		t.Errorf("no match: %s", o.Text)
	}
}

func TestBrokerSelectModelSelector(t *testing.T) {
	c := &fakeCtrl{models: ids("p/m-5", "p/m-6")}
	b := withCtrl(c)
	if id, err := b.SelectModelID("c", "p/m-*"); err != nil || id != "p/m-6" || c.lastSet != [2]string{"c", "p/m-*"} {
		t.Errorf("= %q, %v, set %v", id, err, c.lastSet)
	}
	if err := b.SelectModel("c", "p/x-*"); !errors.Is(err, ErrNoModelMatch) {
		t.Errorf("no match: %v", err)
	}
}

func TestStatusAndErrorForSelector(t *testing.T) {
	c := &fakeCtrl{models: ids("p/m-6"), status: SessionStatus{EffectiveModel: "p/m-6", OverrideModel: "p/m-*"}, setErr: errors.New("no chat yet")}
	b := withCtrl(c)
	text, err := b.Status("c")
	if err != nil || !strings.Contains(text, "- model: `p/m-6` (follows `p/m-*`)") {
		t.Errorf("status = %q, %v", text, err)
	}
	if o := b.model("c", "p/m-*"); o.Text != "❌ no chat yet." {
		t.Errorf("refused set: %q", o.Text)
	}
}
