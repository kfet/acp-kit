package client

import (
	"context"
	"errors"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// recordSink counts what reached the downstream sink.
type recordSink struct {
	n   int
	err error
}

func (r *recordSink) OnUpdate(context.Context, acp.SessionNotification) error {
	r.n++
	return r.err
}

func note(u acp.SessionUpdate) acp.SessionNotification {
	return acp.SessionNotification{SessionId: "s1", Update: u}
}

func TestIsProgress(t *testing.T) {
	progress := map[string]acp.SessionUpdate{
		"agent message": {AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{Content: acp.TextBlock("hi")}},
		"agent thought": {AgentThoughtChunk: &acp.SessionUpdateAgentThoughtChunk{Content: acp.TextBlock("hm")}},
		"tool call":     {ToolCall: &acp.SessionUpdateToolCall{ToolCallId: "t1"}},
		"tool update":   {ToolCallUpdate: &acp.SessionToolCallUpdate{ToolCallId: "t1"}},
	}
	for name, u := range progress {
		if !IsProgress(u) {
			t.Errorf("%s must count as progress", name)
		}
	}
	cosmetic := map[string]acp.SessionUpdate{
		"empty":        {},
		"user chunk":   {UserMessageChunk: &acp.SessionUpdateUserMessageChunk{Content: acp.TextBlock("hi")}},
		"plan":         {Plan: &acp.SessionUpdatePlan{}},
		"commands":     {AvailableCommandsUpdate: &acp.SessionAvailableCommandsUpdate{}},
		"mode":         {CurrentModeUpdate: &acp.SessionCurrentModeUpdate{}},
		"session info": {SessionInfoUpdate: &acp.SessionSessionInfoUpdate{}},
	}
	for name, u := range cosmetic {
		if IsProgress(u) {
			t.Errorf("%s must NOT count as progress", name)
		}
	}
}

// waitCause blocks until ctx is done and returns its cause.
func waitCause(t *testing.T, ctx context.Context) error {
	t.Helper()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-time.After(2 * time.Second):
		t.Fatal("turn context was never cancelled")
		return nil
	}
}

func TestTurnLiveness_NoProgressCuts(t *testing.T) {
	_, ctx, stop := StartTurnLiveness(context.Background(), TurnLivenessConfig{NoProgressTimeout: 20 * time.Millisecond})
	defer stop()
	if got := waitCause(t, ctx); !errors.Is(got, ErrNoProgress) {
		t.Fatalf("cause = %v, want ErrNoProgress", got)
	}
}

func TestTurnLiveness_ProgressResetsTheClock(t *testing.T) {
	live, ctx, stop := StartTurnLiveness(context.Background(), TurnLivenessConfig{NoProgressTimeout: 60 * time.Millisecond})
	defer stop()
	rec := &recordSink{}
	sink := live.Wrap(rec)

	// Five tool_call updates spread over well past the window: a
	// long-running tool must never be cut.
	deadline := time.Now().Add(180 * time.Millisecond)
	for time.Now().Before(deadline) {
		if err := sink.OnUpdate(ctx, note(acp.SessionUpdate{ToolCallUpdate: &acp.SessionToolCallUpdate{ToolCallId: "t1"}})); err != nil {
			t.Fatalf("OnUpdate: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("turn cut while making progress: %v", context.Cause(ctx))
	}
	if rec.n == 0 {
		t.Fatal("updates must still reach the downstream sink")
	}
	// Once progress stops, the window applies again.
	if got := waitCause(t, ctx); !errors.Is(got, ErrNoProgress) {
		t.Fatalf("cause = %v, want ErrNoProgress", got)
	}
}

func TestTurnLiveness_CosmeticUpdateDoesNotReset(t *testing.T) {
	live, ctx, stop := StartTurnLiveness(context.Background(), TurnLivenessConfig{NoProgressTimeout: 60 * time.Millisecond})
	defer stop()
	sink := live.Wrap(&recordSink{})
	// Spinner-equivalent frames at a fast cadence: the turn must still be cut.
	go func() {
		for i := 0; i < 100; i++ {
			_ = sink.OnUpdate(context.Background(), note(acp.SessionUpdate{Plan: &acp.SessionUpdatePlan{}}))
			time.Sleep(5 * time.Millisecond)
		}
	}()
	if got := waitCause(t, ctx); !errors.Is(got, ErrNoProgress) {
		t.Fatalf("cause = %v, want ErrNoProgress", got)
	}
}

func TestTurnLiveness_CeilingOffByDefault(t *testing.T) {
	// A wide window: under -race on a loaded box one sleep can overshoot a
	// tight window and cut the turn for lack of progress, not a ceiling.
	live, ctx, stop := StartTurnLiveness(context.Background(), TurnLivenessConfig{NoProgressTimeout: 250 * time.Millisecond})
	defer stop()
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("MaxTurnDuration <=0 must set no deadline")
	}
	sink := live.Wrap(&recordSink{})
	// Keep making progress for longer than the window.
	for i := 0; i < 30; i++ {
		_ = sink.OnUpdate(ctx, note(acp.SessionUpdate{AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{Content: acp.TextBlock("x")}}))
		time.Sleep(15 * time.Millisecond)
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("no ceiling was configured, yet the turn was cut: %v", context.Cause(ctx))
	}
}

func TestTurnLiveness_CeilingCutsDespiteProgress(t *testing.T) {
	live, ctx, stop := StartTurnLiveness(context.Background(), TurnLivenessConfig{
		NoProgressTimeout: time.Hour,
		MaxTurnDuration:   40 * time.Millisecond,
	})
	defer stop()
	sink := live.Wrap(&recordSink{})
	go func() {
		for i := 0; i < 100; i++ {
			_ = sink.OnUpdate(context.Background(), note(acp.SessionUpdate{ToolCall: &acp.SessionUpdateToolCall{ToolCallId: "t1"}}))
			time.Sleep(5 * time.Millisecond)
		}
	}()
	if _, ok := ctx.Deadline(); !ok {
		t.Fatal("a configured ceiling must be visible as a deadline")
	}
	if got := waitCause(t, ctx); !errors.Is(got, ErrTurnCeiling) {
		t.Fatalf("cause = %v, want ErrTurnCeiling", got)
	}
	stop() // the ceiling's cause must survive a later stop
	if got := context.Cause(ctx); !errors.Is(got, ErrTurnCeiling) {
		t.Fatalf("cause after stop = %v, want ErrTurnCeiling", got)
	}
}

func TestTurnLiveness_StopIsPlainCanceled(t *testing.T) {
	_, ctx, stop := StartTurnLiveness(context.Background(), TurnLivenessConfig{NoProgressTimeout: time.Hour})
	stop()
	got := waitCause(t, ctx)
	if !errors.Is(got, context.Canceled) {
		t.Fatalf("cause = %v, want context.Canceled", got)
	}
	if errors.Is(got, ErrNoProgress) || errors.Is(got, ErrTurnCeiling) {
		t.Fatal("a user-initiated stop must be distinguishable from a liveness cut")
	}
	stop() // idempotent
}

// The no-progress timer can lose a race it should have won: it fires,
// then progress lands before the callback takes the lock. A turn that
// made progress inside the window must be given the remainder, not cut.
func TestTurnLiveness_TimerLosingTheRaceDoesNotCut(t *testing.T) {
	live, ctx, stop := StartTurnLiveness(context.Background(), TurnLivenessConfig{NoProgressTimeout: time.Hour})
	defer stop()
	// Exactly what the expired timer's callback does. lastProgress is
	// within the window, so it must re-arm instead of settling.
	live.fire(ErrNoProgress)
	if err := ctx.Err(); err != nil {
		t.Fatalf("a turn with recent progress was cut: %v", context.Cause(ctx))
	}
	live.mu.Lock()
	done := live.done
	live.mu.Unlock()
	if done {
		t.Fatal("the watcher settled despite recent progress")
	}
	// It still cuts once the window really has elapsed.
	live.mu.Lock()
	live.lastProgress = time.Now().Add(-2 * time.Hour)
	live.mu.Unlock()
	live.fire(ErrNoProgress)
	if got := context.Cause(ctx); !errors.Is(got, ErrNoProgress) {
		t.Fatalf("cause = %v, want ErrNoProgress", got)
	}
}

// A steady stream of progress keeps the turn alive across many windows,
// while the timer keeps firing and re-arming. Updates come every 1% of
// the window, so a cut needs a scheduling stall of about 500ms. The
// old versions used 1ms and 50ms windows: under -race and a loaded host, one
// ordinary stall between two updates exceeded it, and the test flaked.
// The lost race itself is pinned exactly by
// TestTurnLiveness_TimerLosingTheRaceDoesNotCut.
func TestTurnLiveness_TightRaceKeepsTurnAlive(t *testing.T) {
	const window = 500 * time.Millisecond
	live, ctx, stop := StartTurnLiveness(context.Background(), TurnLivenessConfig{NoProgressTimeout: window})
	defer stop()
	sink := live.Wrap(&recordSink{})
	end := time.Now().Add(3 * window)
	for i := 0; time.Now().Before(end); i++ {
		if err := ctx.Err(); err != nil {
			t.Fatalf("cut at iteration %d despite continuous progress: %v", i, context.Cause(ctx))
		}
		_ = sink.OnUpdate(context.Background(), note(acp.SessionUpdate{ToolCall: &acp.SessionUpdateToolCall{ToolCallId: "t1"}}))
		time.Sleep(window / 100)
	}
}

func TestTurnLiveness_DefaultWindow(t *testing.T) {
	live, _, stop := StartTurnLiveness(context.Background(), TurnLivenessConfig{})
	defer stop()
	if live.window != DefaultNoProgressTimeout {
		t.Fatalf("window = %s, want %s", live.window, DefaultNoProgressTimeout)
	}
}

// A progress update landing after the turn was already cut must neither
// resurrect the context nor re-arm a timer nobody will stop.
func TestTurnLiveness_ProgressAfterCutIsInert(t *testing.T) {
	live, ctx, stop := StartTurnLiveness(context.Background(), TurnLivenessConfig{NoProgressTimeout: 20 * time.Millisecond})
	defer stop()
	if got := waitCause(t, ctx); !errors.Is(got, ErrNoProgress) {
		t.Fatalf("cause = %v, want ErrNoProgress", got)
	}
	rec := &recordSink{}
	sink := live.Wrap(rec)
	if err := sink.OnUpdate(context.Background(), note(acp.SessionUpdate{ToolCall: &acp.SessionUpdateToolCall{ToolCallId: "t1"}})); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	if rec.n != 1 {
		t.Fatal("a late update must still be forwarded downstream")
	}
	if !errors.Is(context.Cause(ctx), ErrNoProgress) {
		t.Fatal("a late update must not change the settled cause")
	}
	live.mu.Lock()
	done := live.done
	live.mu.Unlock()
	if !done {
		t.Fatal("a late update must not un-settle the watcher")
	}
}

// The decorator is transparent: a downstream error propagates unchanged.
func TestTurnLiveness_WrapPropagatesDownstreamError(t *testing.T) {
	live, _, stop := StartTurnLiveness(context.Background(), TurnLivenessConfig{NoProgressTimeout: time.Hour})
	defer stop()
	want := errors.New("boom")
	sink := live.Wrap(&recordSink{err: want})
	if err := sink.OnUpdate(context.Background(), note(acp.SessionUpdate{Plan: &acp.SessionUpdatePlan{}})); !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

// wedgeCause is the shape a relay is expected to use for a custom cause:
// its own sentence, wrapping the kit's sentinel so cross-relay
// classification still works.
type wedgeCause struct{ window time.Duration }

func (c wedgeCause) Error() string {
	return "no output for " + c.window.String() + " — it looks wedged"
}
func (c wedgeCause) Unwrap() error { return ErrNoProgress }

type ceilCause struct{}

func (ceilCause) Error() string { return "this turn hit the relay's limit" }
func (ceilCause) Unwrap() error { return ErrTurnCeiling }

// TestTurnLiveness_CustomCauses proves a relay can carry its own
// user-facing sentence on both cuts while errors.Is still identifies the
// condition — the promise every relay's classifier depends on.
func TestTurnLiveness_CustomCauses(t *testing.T) {
	want := wedgeCause{window: 5 * time.Millisecond}
	_, ctx, stop := StartTurnLiveness(context.Background(), TurnLivenessConfig{
		NoProgressTimeout: 5 * time.Millisecond,
		NoProgressCause:   want,
	})
	defer stop()
	<-ctx.Done()
	if got := context.Cause(ctx); got != error(want) {
		t.Fatalf("cause = %v, want the custom cause", got)
	}
	if !errors.Is(context.Cause(ctx), ErrNoProgress) {
		t.Fatal("a custom cause must still classify as ErrNoProgress")
	}

	_, cctx, cstop := StartTurnLiveness(context.Background(), TurnLivenessConfig{
		NoProgressTimeout: time.Hour,
		MaxTurnDuration:   5 * time.Millisecond,
		TurnCeilingCause:  ceilCause{},
	})
	defer cstop()
	<-cctx.Done()
	if got := context.Cause(cctx); got != error(ceilCause{}) {
		t.Fatalf("ceiling cause = %v, want the custom cause", got)
	}
	if !errors.Is(context.Cause(cctx), ErrTurnCeiling) {
		t.Fatal("a custom ceiling cause must still classify as ErrTurnCeiling")
	}
}

// TestTurnLiveness_MisWrappedCauseIsIgnored pins the guard: a cause that
// does not wrap the sentinel it replaces would silently break every
// relay's `errors.Is` classification, so it is dropped.
func TestTurnLiveness_MisWrappedCauseIsIgnored(t *testing.T) {
	rogue := errors.New("i am not a wedge")
	_, ctx, stop := StartTurnLiveness(context.Background(), TurnLivenessConfig{
		NoProgressTimeout: 5 * time.Millisecond,
		NoProgressCause:   rogue,
	})
	defer stop()
	<-ctx.Done()
	if !errors.Is(context.Cause(ctx), ErrNoProgress) {
		t.Fatalf("mis-wrapped cause was honoured: %v", context.Cause(ctx))
	}

	_, cctx, cstop := StartTurnLiveness(context.Background(), TurnLivenessConfig{
		NoProgressTimeout: time.Hour,
		MaxTurnDuration:   5 * time.Millisecond,
		TurnCeilingCause:  rogue,
	})
	defer cstop()
	<-cctx.Done()
	if !errors.Is(context.Cause(cctx), ErrTurnCeiling) {
		t.Fatalf("mis-wrapped ceiling cause was honoured: %v", context.Cause(cctx))
	}
}

// TestTurnLiveness_ProgressWithoutWrap covers the exported watcher half
// used by a relay that classifies updates itself (poe-acp): calling
// Progress directly keeps a turn alive exactly as Wrap would.
func TestTurnLiveness_ProgressWithoutWrap(t *testing.T) {
	l, ctx, stop := StartTurnLiveness(context.Background(), TurnLivenessConfig{
		NoProgressTimeout: 60 * time.Millisecond,
	})
	defer stop()
	for i := 0; i < 5; i++ {
		time.Sleep(20 * time.Millisecond)
		l.Progress()
		if ctx.Err() != nil {
			t.Fatalf("turn cut despite direct Progress calls: %v", context.Cause(ctx))
		}
	}
}

func TestTurnLiveness_WrapKeepsNotices(t *testing.T) {
	live, _, stop := StartTurnLiveness(context.Background(), TurnLivenessConfig{NoProgressTimeout: time.Hour})
	defer stop()
	rec := &noticeSink{}
	ns, ok := live.Wrap(rec).(NoticeSink)
	if !ok {
		t.Fatal("wrapping a NoticeSink must keep OnNotice")
	}
	if err := ns.OnNotice(context.Background(), Notice{Text: "retry"}); err != nil || len(rec.notices) != 1 {
		t.Fatalf("notices = %v, err %v", rec.notices, err)
	}
	if _, ok := live.Wrap(&plainSink{}).(NoticeSink); ok {
		t.Fatal("a sink without OnNotice must not gain one")
	}
}
