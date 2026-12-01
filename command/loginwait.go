package command

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/kfet/acp-kit/client"
)

// AuthWaiter is the OPTIONAL Authenticator capability that learns when a
// pending login ends by any source — including out of band, e.g. a
// device-code login or a browser on the agent host. *client.AgentProc
// implements it (_meta.auth.wait). With it and a Poster, the broker
// drops the pending login and posts the result as soon as it finishes,
// so the user's next message reaches the agent instead of being taken
// as a paste.
//
// The broker only waits when SupportsAuthWait reports the agent announced
// the capability: another agent could take the wait for a fresh login.
type AuthWaiter interface {
	SupportsAuthWait() bool
	WaitAuth(ctx context.Context, sessionID, methodID, id string) (client.AuthResult, error)
}

// loginWaitTimeout bounds one background wait. It outlasts the agent's
// own pending-login timeout, which ends the wait first.
var loginWaitTimeout = 20 * time.Minute

// watchLogin waits in the background for e to finish and announces it
// in convID. A no-op without an AuthWaiter, a Poster, or a login id.
func (b *Broker) watchLogin(convID string, e pendingEntry) {
	w, ok := b.a.(AuthWaiter)
	if !ok || e.authID == "" || !w.SupportsAuthWait() {
		return
	}
	p, ok := b.poster()
	if !ok {
		return
	}
	go b.awaitLogin(w, p, e)
}

// awaitLogin is the body of watchLogin's goroutine.
func (b *Broker) awaitLogin(w AuthWaiter, p Poster, e pendingEntry) {
	ctx, cancel := context.WithTimeout(context.Background(), loginWaitTimeout)
	defer cancel()
	res, err := w.WaitAuth(ctx, e.sessionID, e.methodID, e.authID)
	if err == nil && res.State == "needs_redirect" {
		// An agent without wait support started a second login instead.
		// Drop it; the paste flow still works as before.
		if res.ID != "" && res.ID != e.authID {
			_, _ = b.authenticate(ctx, pendingEntry{methodID: e.methodID, authID: res.ID, sessionID: e.sessionID}, "", true)
		}
		return
	}
	// complete() and cancel() claim the entry first and report the
	// result themselves; only announce a login nobody else handled. Look
	// it up by identity: Rekey may have moved it to another convID.
	convID, ok := b.claimEntry(e)
	if !ok {
		return
	}
	_ = p.PostTo(convID, loginResultText(e, res, err))
}

// loginResultText renders a finished login for an out-of-band post.
func loginResultText(e pendingEntry, res client.AuthResult, err error) string {
	name := strings.TrimPrefix(e.methodID, "oauth-")
	if e.mcpServer != "" {
		name = "MCP server `" + e.mcpServer + "`"
	}
	switch {
	case err != nil:
		return fmt.Sprintf("❌ Login to %s failed: %v\n\nSend `%s` to try again.", name, err, e.retryHint())
	case res.State == "cancelled":
		return fmt.Sprintf("Login to %s was cancelled.", name)
	case e.mcpServer != "":
		return mcpAuthorised(e.mcpServer)
	default:
		return fmt.Sprintf("✅ Signed in to %s.", name)
	}
}

// claim removes convID's pending login if it is still e, and reports
// whether this caller removed it. Exactly one of complete, cancel and
// the background waiter wins each login.
func (b *Broker) claim(convID string, e pendingEntry) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cur, ok := b.pending[convID]; !ok || cur != e {
		return false
	}
	delete(b.pending, convID)
	return true
}

// claimEntry is claim for whichever conversation now holds e. Watched
// entries carry a unique agent login id, so e matches at most one.
func (b *Broker) claimEntry(e pendingEntry) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for convID, cur := range b.pending {
		if cur == e {
			delete(b.pending, convID)
			return convID, true
		}
	}
	return "", false
}

// AuthClassifier is the OPTIONAL Authenticator capability that lets the
// agent decide whether a message sent during a login is a paste.
// *client.AgentProc implements it (_meta.auth.classify). The broker
// uses it only when SupportsAuthClassify reports the agent announced it;
// otherwise every non-command message during a login is the paste.
type AuthClassifier interface {
	SupportsAuthClassify() bool
	ClassifyAuth(ctx context.Context, sessionID, methodID, id, text string) (client.AuthResult, error)
}

// classifier returns the Authenticator as an AuthClassifier when the
// agent announced the capability.
func (b *Broker) classifier() (AuthClassifier, bool) {
	c, ok := b.a.(AuthClassifier)
	if !ok || !c.SupportsAuthClassify() {
		return nil, false
	}
	return c, true
}

// classify sends text to the agent as a possible paste and acts on its
// verdict: a login result ends the login; "unknown_login" drops the
// entry and forwards text as chat; "not_a_paste" or any state the relay
// does not know keeps the login and forwards text as chat (notAPaste).
// The text is never echoed in relay posts: a non-paste may still be a
// secret the user sent to chat.
func (b *Broker) classify(ctx context.Context, c AuthClassifier, convID string, e pendingEntry, text string) (*Outcome, error) {
	res, err := c.ClassifyAuth(ctx, e.sessionID, e.methodID, e.authID, text)
	var re *acp.RequestError
	if err != nil && !errors.As(err, &re) {
		// Transport failure, not a login result: the login may still be
		// pending, so keep it.
		return &Outcome{Text: fmt.Sprintf("Could not reach the agent to check your message (%v). The login is still waiting; send it again, or `%s`.", err, e.cancelHint())}, nil
	}
	if err == nil {
		switch res.State {
		case "unknown_login":
			b.claim(convID, e)
			return nil, nil
		case "ok", "", "cancelled":
		default:
			return b.notAPaste(convID, e)
		}
	}
	// The agent took it as the paste: the login is over.
	if !b.claim(convID, e) {
		// The background waiter already announced this login.
		return nil, nil
	}
	return loginOutcome(e, res, err), nil
}

// notAPaste handles a message that arrives during a login but is not a
// code or URL. With a Poster it forwards the message to the agent and
// posts a reminder that the login is still waiting; without one it
// keeps the message back and says so. It never drops a message silently.
func (b *Broker) notAPaste(convID string, e pendingEntry) (*Outcome, error) {
	hint := fmt.Sprintf("A login is still waiting (%s): paste the code or redirect URL, or send `%s`.", e.methodID, e.cancelHint())
	if p, ok := b.poster(); ok {
		_ = p.PostTo(convID, "ℹ️ "+hint+" Your message went to the agent.")
		return nil, nil
	}
	return &Outcome{Text: "Your message was not sent. " + hint}, nil
}
