package client

import (
	"context"
	"errors"
	"fmt"

	acp "github.com/coder/acp-go-sdk"
)

// ErrTitleUnsupported is returned by SetTitle, without any RPC, when the
// agent did not advertise sessionCapabilities.title. ACP forbids calling
// session/set_title in that case.
var ErrTitleUnsupported = errors.New("acp: agent does not support session/set_title (sessionCapabilities.title not advertised)")

// SetTitle calls session/set_title to give session sid a user-chosen
// title. A client-set title takes priority over any title the agent
// generates. It returns the title the agent stored, which may differ
// from title if the agent normalized it; display that value. Without
// Caps().SessionTitle it returns ErrTitleUnsupported and sends nothing.
func (a *AgentProc) SetTitle(ctx context.Context, sid acp.SessionId, title string) (string, error) {
	if !a.Caps().SessionTitle {
		return "", fmt.Errorf("set title: %w", ErrTitleUnsupported)
	}
	g, wire, err := a.route(ctx, sid)
	if err != nil {
		return "", err
	}
	resp, err := rpc[acp.UnstableSetSessionTitleResponse](ctx, g, acp.AgentMethodSessionSetTitle, acp.UnstableSetSessionTitleRequest{
		SessionId: wire,
		Title:     title,
	})
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	if _, ok := a.sinks[sid]; ok {
		a.titles[sid] = resp.Title
	}
	a.mu.Unlock()
	return resp.Title, nil
}

// SessionTitle returns session sid's title as last reported by the agent
// in a session_info_update or stored by SetTitle. ok is false when no
// title is known (never reported, or cleared with null).
func (a *AgentProc) SessionTitle(sid acp.SessionId) (title string, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	title, ok = a.titles[sid]
	return title, ok
}

// noteTitleLocked applies a session_info_update title patch: a value
// sets it, null clears it, unset leaves it alone. a.mu held.
func (a *AgentProc) noteTitleLocked(sid acp.SessionId, p acp.Patch[string]) {
	if v, ok := p.Value(); ok {
		a.titles[sid] = v
	} else if p.IsNull() {
		delete(a.titles, sid)
	}
}
