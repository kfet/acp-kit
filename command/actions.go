// This file is the session-control surface as ACTIONS rather than as
// chat text.
//
// # Why it exists
//
// The relay now has two front ends onto the same controls: the
// `!command` a human types, and the self-hosted MCP tools an agent
// calls mid-turn (see acp-kit/relaytool). If those two grew their own
// implementations they would drift — which is exactly the mistake the
// pre-v0.6.0 relays made with the command surface itself, and exactly
// what this package was created to correct. So there is one
// implementation: the exported methods below. The `!` handlers in
// command.go render their results as chat prose; relaytool hands the
// same results to the agent. Neither reaches the Controller directly.
//
// The rule to keep: nothing in command.go may call b.ctrl for anything
// an action here already does.
package command

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kfet/acp-kit/client"
	"github.com/kfet/acp-kit/schedule"
)

// ErrNoController is returned by every action when the relay wired no
// Controller. The chat front end renders it as prose; the MCP front end
// surfaces it as a tool error.
var ErrNoController = errors.New("session control is unavailable")

// Poster is the OPTIONAL capability behind the agent-facing `post`
// tool: it sends a message into a conversation OUT OF BAND, outside
// any turn's streamed answer. It is what makes "go do X and tell me
// when it lands" expressible — progress on a long turn, or a result
// that arrives after the turn that started it has ended.
//
// It is optional because not every relay can do it. A relay that
// answers one HTTP request per turn (poe-acp) has no channel to speak
// on once that request is over, so it must not advertise the tool.
//
// # Blast radius
//
// PostTo takes the conversation token the tool call was bound to and
// NOTHING else. There is deliberately no target parameter: an agent
// that can post into arbitrary channels is a new and serious
// capability — a prompt-injected agent would gain a realm-wide
// megaphone — so in v1 it is not gated behind config, it is simply not
// expressible. Widening this later means adding a parameter, a config
// allowlist and a threat model, in that order.
type Poster interface {
	PostTo(convID, text string) error
}

// IDPoster is an OPTIONAL refinement of Poster for a relay whose posts
// have message ids the agent can act on later — for example to add a
// reaction to the message it just posted. PostToIDs returns the ids of
// every message the post put on the surface, oldest first. A relay
// that has no such ids implements only Poster.
type IDPoster interface {
	PostToIDs(convID, text string) ([]string, error)
}

// Scheduler is the OPTIONAL capability behind scheduled prompts. A
// relay implements it over acp-kit/schedule; see that package for the
// runaway bounds, which are the reason this is not simply a timer.
//
// Optional for the same reason as Poster: firing a schedule means
// injecting a prompt into a conversation unprompted, which a
// request/response relay cannot do.
type Scheduler interface {
	// CanSchedule reports whether scheduling is available RIGHT NOW.
	//
	// A type assertion can only answer "this relay could schedule";
	// it cannot answer "and the operator turned it on". zulip-acp
	// implements Scheduler unconditionally but only has a store when
	// `relay_mcp` is set, and without this the chat surface would
	// advertise `!schedules` on a relay where nothing can ever be
	// armed. Everything gates on it in one place — see Broker.scheduler
	// — so `!help`, the commands, Status and the MCP tools appear and
	// disappear together.
	CanSchedule() bool
	// Schedule arms a prompt. Budgets and the caps are enforced by the
	// store, not by the caller.
	Schedule(convID, text string, at time.Time, every time.Duration, b schedule.Budget) (schedule.Item, error)
	// Retime moves an armed item and sets its repeat; see
	// schedule.Store.Retime for who may change the budget.
	Retime(convID, id string, at time.Time, every time.Duration, b schedule.Budget) (schedule.Item, error)
	// Schedules lists what is armed for the conversation.
	Schedules(convID string) []schedule.Item
	// Unschedule disarms one item, scoped to the conversation.
	Unschedule(convID, id string) error
}

// SetPoster supplies the Poster capability separately from the
// Controller, for a relay whose Controller is not its own type (a
// convo.Manager's). It takes precedence over the Controller's own.
func (b *Broker) SetPoster(p Poster) { b.post = p }

// SetScheduler supplies the Scheduler capability separately from the
// Controller; see SetPoster.
func (b *Broker) SetScheduler(s Scheduler) { b.sched = s }

// poster returns the Poster capability, if the relay has one.
func (b *Broker) poster() (Poster, bool) {
	if b.post != nil {
		return b.post, true
	}
	if b.ctrl == nil {
		return nil, false
	}
	p, ok := b.ctrl.(Poster)
	return p, ok
}

// scheduler returns the Controller's Scheduler capability, if it has
// one AND scheduling is actually switched on. This is the single gate:
// every other mention of scheduling in this package goes through it.
func (b *Broker) scheduler() (Scheduler, bool) {
	s, ok := b.sched, b.sched != nil
	if !ok && b.ctrl != nil {
		s, ok = b.ctrl.(Scheduler)
	}
	if !ok || !s.CanSchedule() {
		return nil, false
	}
	return s, true
}

// CanPost reports whether the relay can post out of band.
func (b *Broker) CanPost() bool { _, ok := b.poster(); return ok }

// CanSchedule reports whether the relay can schedule prompts.
func (b *Broker) CanSchedule() bool { _, ok := b.scheduler(); return ok }

// --- actions -------------------------------------------------------------

// Status renders one compact snapshot of everything a caller might ask
// about: the conversation's model / thinking / session plus the relay
// process's version / uptime / conversations.
//
// Rendered as a short bullet list — it has to read well on a phone, so
// no tables and no wide lines; conversation state first, relay after.
// The agent reads the same markdown, which is fine: it is the same
// facts, and a second "structured" rendering would be a second thing to
// keep in step.
func (b *Broker) Status(convID string) (string, error) {
	return b.StatusContext(context.Background(), convID)
}

// StatusContext is Status with the caller's context, handed to a
// Controller that implements ContextStatusReporter.
func (b *Broker) StatusContext(ctx context.Context, convID string) (string, error) {
	if b.ctrl == nil {
		return "", ErrNoController
	}
	var st SessionStatus
	var ri RelayInfo
	if cs, ok := b.ctrl.(ContextStatusReporter); ok {
		st, ri = cs.StatusForContext(ctx, convID), cs.RelayInfoContext(ctx, convID)
	} else {
		st, ri = b.ctrl.StatusFor(convID), b.ctrl.RelayInfo(convID)
	}
	var sb strings.Builder
	sb.WriteString("**Status**\n\n")
	if st.Where != "" {
		fmt.Fprintf(&sb, "- here: %s\n", st.Where)
	}
	fmt.Fprintf(&sb, "- model: `%s`", st.EffectiveModel)
	if IsSelector(st.OverrideModel) {
		fmt.Fprintf(&sb, " (follows `%s`)", st.OverrideModel)
	} else if st.OverrideModel != "" {
		fmt.Fprintf(&sb, " (set via %smodel)", DisplaySigil)
	}
	sb.WriteString("\n")
	if st.Thinking != "" {
		fmt.Fprintf(&sb, "- thinking: %s\n", st.Thinking)
	}
	sess := "none yet (fresh on next message)"
	if st.HasSession {
		sess = "active"
	}
	if ri.SessionID != "" {
		sess += " `" + ri.SessionID + "`"
	}
	fmt.Fprintf(&sb, "- session: %s\n", sess)
	if st.ConvID != "" {
		fmt.Fprintf(&sb, "- conversation: `%s`\n", st.ConvID)
	}
	if st.StateDir != "" {
		fmt.Fprintf(&sb, "- state dir: `%s`\n", st.StateDir)
	}
	if st.TurnRunning {
		fmt.Fprintf(&sb, "- turn running: yes — `%sstop` interrupts it\n", DisplaySigil)
	}
	if st.ContextSize > 0 {
		fmt.Fprintf(&sb, "- context: %s / %s tokens (%d%%)\n",
			FormatTokens(st.ContextUsed), FormatTokens(st.ContextSize), st.ContextUsed*100/st.ContextSize)
	} else if st.ContextUsed > 0 {
		fmt.Fprintf(&sb, "- context: %s tokens\n", FormatTokens(st.ContextUsed))
	}
	if st.Cost != "" {
		fmt.Fprintf(&sb, "- cost: %s\n", st.Cost)
	}
	if st.LastActivity != "" {
		fmt.Fprintf(&sb, "- last activity: %s ago\n", st.LastActivity)
	}
	sb.WriteString(b.signedInLine(ctx))
	fmt.Fprintf(&sb, "- models available: %d\n", st.ModelsAvailable)
	if ri.Version != "" {
		fmt.Fprintf(&sb, "- relay: `%s`\n", ri.Version)
	}
	if ri.Uptime != "" {
		fmt.Fprintf(&sb, "- uptime: %s\n", ri.Uptime)
	}
	if agent := strings.TrimSpace(ri.AgentName + " " + ri.AgentVersion); agent != "" {
		fmt.Fprintf(&sb, "- agent: `%s`\n", agent)
	}
	if ri.AgentCmd != "" {
		fmt.Fprintf(&sb, "- agent cmd: `%s`\n", ri.AgentCmd)
	}
	fmt.Fprintf(&sb, "- active conversations: %d\n", ri.ActiveSessions)
	if n := len(b.scheduleList(convID)); n > 0 {
		fmt.Fprintf(&sb, "- schedules armed here: %d — `%sschedules` lists them\n", n, DisplaySigil)
	}
	return sb.String(), nil
}

// MatchModels selects the models a `!model <filter>` listing names, in
// ranked order. An empty filter matches everything (agent order);
// otherwise the top-tier fuzzy ResolveModel candidates come first,
// then every other model whose ID or Name holds the filter as a
// case-insensitive substring, in agent order.
// The result is always a fresh slice, never an alias of all.
//
// Exported because a relay may render the SAME selection onto a
// surface this package cannot know about — zulip-acp narrows its
// votable model poll with it (internal/handler/opts.go). If a relay
// re-implemented the rule, the poll and this listing's prose would
// disagree about what "opus" matches, and a user would be told two
// different things about one filter. There is one matcher, here, and
// ModelList itself uses it.
func MatchModels(all []client.ModelInfo, filter string) []client.ModelInfo {
	f := strings.ToLower(strings.TrimSpace(filter))
	matched := make([]client.ModelInfo, 0, len(all))
	if f == "" {
		return append(matched, all...)
	}
	// The best-ranked fuzzy candidates go first. They are only the
	// TOP tier, so they never limit the result: every model whose id
	// or name holds the filter follows, in agent order.
	_, ranked := ResolveModel(all, filter)
	seen := make(map[string]bool, len(ranked))
	for _, m := range ranked {
		seen[m.ID] = true
		matched = append(matched, m)
	}
	for _, m := range all {
		if seen[m.ID] {
			continue
		}
		if strings.Contains(strings.ToLower(m.ID), f) || strings.Contains(strings.ToLower(m.Name), f) {
			seen[m.ID] = true
			matched = append(matched, m)
		}
	}
	return matched
}

// ModelList renders the available model ids, optionally filtered by
// substring.
func (b *Broker) ModelList(filter string) (string, error) {
	if b.ctrl == nil {
		return "", ErrNoController
	}
	all, current := b.ctrl.AvailableModels()
	if len(all) == 0 {
		return fmt.Sprintf("No models available — connect a provider with `%slogin`.", DisplaySigil), nil
	}
	matched := MatchModels(all, filter)
	var sb strings.Builder
	if filter == "" {
		fmt.Fprintf(&sb, "%d models available (current: `%s`). `%smodel <id>` to switch, `%smodel <filter>` to narrow:\n\n",
			len(all), current, DisplaySigil, DisplaySigil)
	} else {
		fmt.Fprintf(&sb, "%d model(s) match %q (current: `%s`):\n\n", len(matched), filter, current)
	}
	if len(matched) == 0 {
		fmt.Fprintf(&sb, "(none match %q — try `%smodel` for the full list)\n", filter, DisplaySigil)
		return sb.String(), nil
	}
	for i, m := range matched {
		if i >= modelsListCap {
			fmt.Fprintf(&sb, "…and %d more (filter to narrow).\n", len(matched)-modelsListCap)
			break
		}
		marker := ""
		if m.ID == current {
			marker = " ←"
		}
		fmt.Fprintf(&sb, "- `%s`%s\n", m.ID, marker)
	}
	return sb.String(), nil
}

// SelectModel switches the sticky model for the conversation. modelID
// may be a selector (see LatestModel): the conversation then follows the
// newest model that it matches.
func (b *Broker) SelectModel(convID, modelID string) error {
	_, err := b.SelectModelID(convID, modelID)
	return err
}

// SelectModelID is SelectModel, and it also returns the exact id that a
// selector resolves to now, for the caller to report.
func (b *Broker) SelectModelID(convID, modelID string) (string, error) {
	if b.ctrl == nil {
		return "", ErrNoController
	}
	all, _ := b.ctrl.AvailableModels()
	id, err := SelectModelID(all, modelID)
	if err != nil {
		return "", err
	}
	return id, b.ctrl.SetModelOverride(convID, modelID)
}

// NewSession drops the conversation's live session so the next turn
// starts fresh.
func (b *Broker) NewSession(convID string) error {
	if b.ctrl == nil {
		return ErrNoController
	}
	if err := b.ctrl.ResetSession(convID); err != nil {
		return err
	}
	b.dropSessionLogin(convID)
	return nil
}

// dropSessionLogin abandons a pending `!mcp login` once its session is
// gone: the next message would otherwise be swallowed as a paste for a
// session that no longer exists. The agent is told to cancel, best
// effort. A provider login is not tied to a session and survives.
func (b *Broker) dropSessionLogin(convID string) {
	b.mu.Lock()
	e, ok := b.pending[convID]
	if ok && e.sessionID != "" {
		delete(b.pending, convID)
	}
	b.mu.Unlock()
	if ok && e.sessionID != "" {
		_, _ = b.authenticate(context.Background(), e, "", true)
	}
}

// Rekey moves the conversation's pending login from token from to
// token to. A relay whose conversation token can change — zulip-acp
// keys a conversation by its topic, and a topic can be renamed — calls
// it when the token changes, so the paste that finishes the login is
// still recognised where the conversation now is.
//
// When to already waits for a login, that one is kept and the one
// under from is cancelled, best effort: one conversation has one
// pending login. from == to is a no-op.
func (b *Broker) Rekey(from, to string) {
	if from == to {
		return
	}
	b.mu.Lock()
	e, ok := b.pending[from]
	_, clash := b.pending[to]
	if ok {
		delete(b.pending, from)
		if !clash {
			b.pending[to] = e
		}
	}
	b.mu.Unlock()
	if ok && clash {
		_, _ = b.authenticate(context.Background(), e, "", true)
	}
}

// Post sends a message into the conversation out of band. See Poster
// for why there is no target.
func (b *Broker) Post(convID, text string) error {
	p, ok := b.poster()
	if !ok {
		return errors.New("this relay cannot post out of band")
	}
	if strings.TrimSpace(text) == "" {
		return errors.New("nothing to post")
	}
	return p.PostTo(convID, text)
}

// PostIDs is Post, but returns the ids of the posted messages when the
// relay's Poster is an IDPoster. Otherwise it posts with PostTo and
// returns no ids.
func (b *Broker) PostIDs(convID, text string) ([]string, error) {
	p, ok := b.poster()
	if !ok {
		return nil, errors.New("this relay cannot post out of band")
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("nothing to post")
	}
	if ip, ok := p.(IDPoster); ok {
		return ip.PostToIDs(convID, text)
	}
	return nil, p.PostTo(convID, text)
}

// Schedule arms a prompt to be injected into the conversation later.
func (b *Broker) Schedule(convID, text string, at time.Time, every time.Duration, bud schedule.Budget) (schedule.Item, error) {
	s, ok := b.scheduler()
	if !ok {
		return schedule.Item{}, errors.New("this relay cannot schedule prompts")
	}
	return s.Schedule(convID, text, at, every, bud)
}

// Retime moves one of the conversation's schedules.
func (b *Broker) Retime(convID, id string, at time.Time, every time.Duration, bud schedule.Budget) (schedule.Item, error) {
	s, ok := b.scheduler()
	if !ok {
		return schedule.Item{}, errors.New("this relay cannot schedule prompts")
	}
	return s.Retime(convID, id, at, every, bud)
}

// ScheduleList returns the conversation's armed schedules.
func (b *Broker) ScheduleList(convID string) ([]schedule.Item, error) {
	if _, ok := b.scheduler(); !ok {
		return nil, errors.New("this relay cannot schedule prompts")
	}
	return b.scheduleList(convID), nil
}

// scheduleList is the error-free read used by Status, which mentions
// schedules only when there are any and must not care whether the
// capability exists.
func (b *Broker) scheduleList(convID string) []schedule.Item {
	s, ok := b.scheduler()
	if !ok {
		return nil
	}
	return s.Schedules(convID)
}

// Unschedule disarms one of the conversation's schedules.
func (b *Broker) Unschedule(convID, id string) error {
	s, ok := b.scheduler()
	if !ok {
		return errors.New("this relay cannot schedule prompts")
	}
	if id == "" {
		return errors.New("which one? pass the id from the schedules listing")
	}
	return s.Unschedule(convID, id)
}

// RenderSchedules renders an armed-schedule listing for a human.
//
// Times are absolute UTC rather than relative ("in 12m") on purpose:
// the listing is also what the agent reads back through
// list_schedules, and a relative time is only true at the instant it
// is rendered.
func RenderSchedules(items []schedule.Item) string {
	if len(items) == 0 {
		return "Nothing scheduled here."
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "**Scheduled here** (%d) — `%sunschedule <id>` cancels one:\n\n", len(items), DisplaySigil)
	for _, it := range items {
		fmt.Fprintf(&sb, "- `%s` — %s", it.ID, it.At.UTC().Format("2006-01-02 15:04 MST"))
		if it.Every > 0 {
			fmt.Fprintf(&sb, ", every %s", it.Every)
		}
		if it.Fires > 0 {
			fmt.Fprintf(&sb, ", fired %d×", it.Fires)
		}
		fmt.Fprintf(&sb, "; budget: %d fires left, until %s", it.FiresLeft(), it.Until.UTC().Format("2006-01-02 15:04 MST"))
		if it.Silent > 0 {
			fmt.Fprintf(&sb, ", %d silent in a row", it.Silent)
		}
		fmt.Fprintf(&sb, "\n  %s\n", oneLine(it.Text))
	}
	return sb.String()
}

// scheduleSummaryCap bounds how much of a scheduled prompt a listing
// echoes back.
const scheduleSummaryCap = 120

// oneLine flattens a prompt to a single truncated line, so a listing of
// ten schedules stays readable on a phone.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > scheduleSummaryCap {
		return s[:scheduleSummaryCap] + "…"
	}
	return s
}

// FormatTokens renders a token count compactly for a phone screen:
// 950, 12.3k, 1.2M.
func FormatTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + "M"
	case n >= 1_000:
		return strconv.FormatFloat(float64(n)/1e3, 'f', 1, 64) + "k"
	}
	return strconv.Itoa(n)
}
