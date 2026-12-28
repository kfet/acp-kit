package statusline

// The topic states a relay can record for a conversation: what the
// user must do with it.
const (
	StateNeedsYou = "needs_you"
	StateFYI      = "fyi"
	StateWaiting  = "waiting"
	StateBlocked  = "blocked"
	StateDone     = "done"
)

// StateSegment returns the footer segment for a topic state, or ""
// when there is nothing to show: no state, or one this version does
// not know.
//
// fyi and done look the same, because for the reader both mean that
// the work is finished. live says that work still goes on or was cut
// off (a pending schedule, a stopped turn): then a finished state shows
// nothing, so the footer never says done too early.
func StateSegment(state string, live bool) string {
	switch state {
	case StateDone, StateFYI:
		if live {
			return ""
		}
		return "✅ done"
	case StateNeedsYou:
		return "👉 needs you"
	case StateWaiting:
		return "⏳ waiting"
	case StateBlocked:
		return "⛔ blocked"
	}
	return ""
}
