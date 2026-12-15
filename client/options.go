package client

import (
	"context"
	"errors"
	"fmt"

	acp "github.com/coder/acp-go-sdk"
)

// ErrOptionsUnsupported is returned by SessionOptions, without any RPC,
// when the agent did not advertise sessionCapabilities.options. ACP
// forbids calling session/options in that case.
var ErrOptionsUnsupported = errors.New("acp: agent does not support session/options (sessionCapabilities.options not advertised)")

// SessionOptions calls session/options: the config options a session in
// cwd would start with, without creating or resuming one. With a non-empty
// sid it asks about that existing session instead. The model option, if
// any, also refreshes the process-wide list Models() serves. Without
// Caps().SessionOptions it returns ErrOptionsUnsupported and sends nothing.
//
// The answer is a snapshot; ACP asks clients not to poll it.
func (a *AgentProc) SessionOptions(ctx context.Context, cwd string, sid acp.SessionId) ([]acp.SessionConfigOption, error) {
	if !a.Caps().SessionOptions {
		return nil, fmt.Errorf("session options: %w", ErrOptionsUnsupported)
	}
	req := acp.UnstableSessionOptionsRequest{Cwd: cwd}
	g, err := a.live(ctx)
	if sid != "" {
		var wire acp.SessionId
		g, wire, err = a.route(ctx, sid)
		req.SessionId = &wire
	}
	if err != nil {
		return nil, err
	}
	resp, err := rpc[sessionResponse](ctx, g, acp.AgentMethodSessionOptions, req)
	if err != nil {
		return nil, err
	}
	if ms := resp.modelState(); ms != nil {
		a.mu.Lock()
		a.models = ms
		a.mu.Unlock()
	}
	return resp.ConfigOptions, nil
}
