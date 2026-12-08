package command

import (
	"context"
	"strings"

	"github.com/kfet/acp-kit/client"
)

// AuthStatuser is an OPTIONAL interface the Authenticator may also
// implement (*client.AgentProc does): the ACP auth/status method,
// stabilized 2026-12-07. With it the broker can tell, before any session
// exists, whether the user must sign in, and `!status` shows the account
// in use.
type AuthStatuser interface {
	SupportsAuthStatus() bool
	AuthStatus(ctx context.Context) (client.AuthStatus, error)
}

// authStatus asks the agent for its auth status. ok is false when the
// Authenticator does not implement AuthStatuser, the agent did not
// advertise the capability, or the call failed.
func (b *Broker) authStatus(ctx context.Context) (client.AuthStatus, bool) {
	as, ok := b.a.(AuthStatuser)
	if !ok || !as.SupportsAuthStatus() {
		return client.AuthStatus{}, false
	}
	st, err := as.AuthStatus(ctx)
	return st, err == nil
}

// LoginNeeded reports whether the agent says the user is not signed in,
// and if so returns the same guidance as OfferLogin. A relay calls it
// before it creates a session so the user is offered a login up front
// instead of after a failed prompt. Each call is an auth/status round
// trip, so call it when creating a session, not per message. It returns ("", false) whenever the
// agent cannot say (no auth/status support, an error, or a state other
// than unauthenticated): the relay then goes ahead as before.
func (b *Broker) LoginNeeded(ctx context.Context) (string, bool) {
	st, ok := b.authStatus(ctx)
	if !ok || !st.NeedsLogin() {
		return "", false
	}
	return b.OfferLogin(), true
}

// signedInLine renders the auth status for `!status`, or "" when the
// agent cannot report it.
func (b *Broker) signedInLine(ctx context.Context) string {
	st, ok := b.authStatus(ctx)
	if !ok {
		return ""
	}
	switch st.State {
	case client.AuthUnauthenticated:
		return "- signed in: no — `" + DisplaySigil + "login` to connect a provider\n"
	case client.AuthNotRequired:
		return "- signed in: not required\n"
	case client.AuthAuthenticated:
		var active []string
		for _, a := range st.Accounts {
			if a.Active {
				active = append(active, accountLabel(a))
			}
		}
		if len(active) == 0 {
			return "- signed in: yes\n"
		}
		return "- signed in: " + strings.Join(active, ", ") + "\n"
	}
	return ""
}

// accountLabel is the label plus the email when the agent gave one.
func accountLabel(a client.AuthAccount) string {
	if a.Email != "" && a.Email != a.Label {
		return a.Label + " (" + a.Email + ")"
	}
	return a.Label
}
