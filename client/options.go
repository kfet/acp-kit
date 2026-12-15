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

// ErrOptionsSessionUnsupported is returned by SessionOptions, without any
// RPC, for a non-empty sid when the agent supports neither session/load nor
// session/resume. ACP forbids sending sessionId on session/options then.
var ErrOptionsSessionUnsupported = errors.New("acp: session/options with a sessionId needs loadSession or sessionCapabilities.resume")

// SessionOptions calls session/options: the config options a session in
// cwd would start with, without creating or resuming one. With a non-empty
// sid it asks about that existing session instead; that needs
// Caps().LoadSession or Caps().ResumeSession (else
// ErrOptionsSessionUnsupported, nothing sent). The model option, if
// any, also refreshes the process-wide list Models() serves, as a
// session/new or session/resume response does. Without
// Caps().SessionOptions it returns ErrOptionsUnsupported and sends nothing.
//
// The answer is a snapshot; ACP asks clients not to poll it.
func (a *AgentProc) SessionOptions(ctx context.Context, cwd string, sid acp.SessionId) ([]acp.SessionConfigOption, error) {
	caps := a.Caps()
	if !caps.SessionOptions {
		return nil, fmt.Errorf("session options: %w", ErrOptionsUnsupported)
	}
	if sid != "" && !caps.LoadSession && !caps.ResumeSession {
		return nil, fmt.Errorf("session options: %w", ErrOptionsSessionUnsupported)
	}
	req := acp.UnstableSessionOptionsRequest{Cwd: cwd}
	var g *gen
	var err error
	if sid == "" {
		g, err = a.live(ctx)
	} else {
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
