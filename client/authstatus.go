// Authentication status (ACP auth/status, stabilized 2026-12-07) and the
// standard logout method (stabilized 2026-05-21).
package client

import (
	"context"
	"encoding/json"
	"errors"

	acp "github.com/coder/acp-go-sdk"
)

// AuthState is the agent's sign-in state as reported by auth/status.
type AuthState string

// AuthState values. The spec defines exactly these four; anything else an
// agent sends is passed through unchanged and should be treated as unknown.
const (
	AuthAuthenticated   AuthState = "authenticated"
	AuthUnauthenticated AuthState = "unauthenticated"
	AuthNotRequired     AuthState = "not_required"
	AuthUnknown         AuthState = "unknown"
)

// AuthAccount is one account or credential the agent has configured. It
// is for display only.
type AuthAccount struct {
	Label        string
	Name         string
	Email        string
	Organization string
	Description  string
	// Active is true for an account the agent is using now.
	Active bool
}

// AuthStatus is an auth/status answer or an auth/status_update.
type AuthStatus struct {
	State    AuthState
	Accounts []AuthAccount
}

// NeedsLogin reports whether the agent says the user must sign in before
// a session can work. unknown and not_required do not need a login.
func (s AuthStatus) NeedsLogin() bool { return s.State == AuthUnauthenticated }

// ErrAuthStatusUnsupported is returned by AuthStatus when the agent did not
// advertise agentCapabilities.auth.status.
var ErrAuthStatusUnsupported = errors.New("acp agent: auth/status not supported")

// ErrLogoutUnsupported is returned by Logout when the agent did not
// advertise agentCapabilities.auth.logout.
var ErrLogoutUnsupported = errors.New("acp agent: logout not supported")

// SupportsAuthStatus reports agentCapabilities.auth.status.
func (a *AgentProc) SupportsAuthStatus() bool { return a.Caps().AuthStatus }

// AuthStatus asks the agent whether the user is signed in (auth/status).
// The answer is also cached; see LastAuthStatus.
func (a *AgentProc) AuthStatus(ctx context.Context) (AuthStatus, error) {
	if !a.Caps().AuthStatus {
		return AuthStatus{}, ErrAuthStatusUnsupported
	}
	g, err := a.live(ctx)
	if err != nil {
		return AuthStatus{}, err
	}
	resp, err := rpc[acp.UnstableAuthStatusResponse](ctx, g, acp.AgentMethodAuthStatus, acp.UnstableAuthStatusRequest{})
	if err != nil {
		return AuthStatus{}, err
	}
	st := authStatusOf(resp.State, resp.Accounts)
	a.noteAuthStatus(st)
	return st, nil
}

// LastAuthStatus returns the most recent auth status the agent reported,
// by an AuthStatus call or an auth/status_update notification. ok is false
// until one has arrived. It is reset when the agent respawns.
func (a *AgentProc) LastAuthStatus() (st AuthStatus, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.authStatus == nil {
		return AuthStatus{}, false
	}
	return *a.authStatus, true
}

// Logout signs the user out of the agent (the standard logout method).
func (a *AgentProc) Logout(ctx context.Context) error {
	if !a.Caps().Logout {
		return ErrLogoutUnsupported
	}
	g, err := a.live(ctx)
	if err != nil {
		return err
	}
	_, err = rpc[json.RawMessage](ctx, g, acp.AgentMethodLogout, acp.LogoutRequest{})
	return err
}

// handleAuthStatusUpdate records an auth/status_update notification and
// passes it to Config.OnAuthStatus. A malformed one is dropped.
func (a *AgentProc) handleAuthStatusUpdate(params json.RawMessage) {
	var n acp.UnstableAuthStatusUpdateNotification
	if json.Unmarshal(params, &n) != nil {
		return
	}
	a.noteAuthStatus(authStatusOf(n.State, n.Accounts))
}

func (a *AgentProc) noteAuthStatus(st AuthStatus) {
	a.mu.Lock()
	a.authStatus = &st
	a.mu.Unlock()
	if f := a.cfg.OnAuthStatus; f != nil {
		f(st)
	}
}

func authStatusOf(state acp.UnstableAuthState, accts []acp.UnstableAuthAccount) AuthStatus {
	st := AuthStatus{State: AuthState(state)}
	for _, c := range accts {
		st.Accounts = append(st.Accounts, AuthAccount{
			Label:        c.Label,
			Name:         deref(c.Name),
			Email:        deref(c.Email),
			Organization: deref(c.Organization),
			Description:  deref(c.Description),
			Active:       c.Active != nil && *c.Active,
		})
	}
	return st
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
