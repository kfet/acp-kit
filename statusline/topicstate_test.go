package statusline

import "testing"

func TestStateSegment(t *testing.T) {
	for _, c := range []struct{ state, idle, live string }{
		{StateDone, "✅ done", ""},
		{StateFYI, "✅ done", ""},
		{StateNeedsYou, "👉 needs you", "👉 needs you"},
		{StateWaiting, "⏳ waiting", "⏳ waiting"},
		{StateBlocked, "⛔ blocked", "⛔ blocked"},
		{"", "", ""},
		{"later", "", ""},
	} {
		if got := StateSegment(c.state, false); got != c.idle {
			t.Errorf("StateSegment(%q, false) = %q, want %q", c.state, got, c.idle)
		}
		if got := StateSegment(c.state, true); got != c.live {
			t.Errorf("StateSegment(%q, true) = %q, want %q", c.state, got, c.live)
		}
	}
}
