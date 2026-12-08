package command

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kfet/acp-kit/client"
)

// statusAuth is a fakeAuth that also implements AuthStatuser.
type statusAuth struct {
	*fakeAuth
	supported bool
	st        client.AuthStatus
	err       error
}

func (s *statusAuth) SupportsAuthStatus() bool { return s.supported }
func (s *statusAuth) AuthStatus(context.Context) (client.AuthStatus, error) {
	return s.st, s.err
}

func TestLoginNeeded(t *testing.T) {
	ctx := context.Background()
	if _, need := New(newFake()).LoginNeeded(ctx); need {
		t.Fatal("no AuthStatuser: never needed")
	}
	sa := &statusAuth{fakeAuth: newFake(), st: client.AuthStatus{State: client.AuthUnauthenticated}}
	if _, need := New(sa).LoginNeeded(ctx); need {
		t.Fatal("unsupported: never needed")
	}
	sa.supported = true
	text, need := New(sa).LoginNeeded(ctx)
	if !need || !strings.Contains(text, "login anthropic") {
		t.Fatalf("need=%v text=%q", need, text)
	}
	sa.err = errors.New("boom")
	if _, need := New(sa).LoginNeeded(ctx); need {
		t.Fatal("error: not needed")
	}
	sa.err = nil
	sa.st.State = client.AuthAuthenticated
	if _, need := New(sa).LoginNeeded(ctx); need {
		t.Fatal("authenticated: not needed")
	}
}

func TestSignedInLine(t *testing.T) {
	ctx := context.Background()
	sa := &statusAuth{fakeAuth: newFake(), supported: true}
	b := New(sa)
	for _, c := range []struct {
		st   client.AuthStatus
		want string
	}{
		{client.AuthStatus{State: client.AuthUnauthenticated}, "signed in: no"},
		{client.AuthStatus{State: client.AuthNotRequired}, "signed in: not required"},
		{client.AuthStatus{State: client.AuthAuthenticated}, "signed in: yes"},
		{client.AuthStatus{State: client.AuthAuthenticated, Accounts: []client.AuthAccount{
			{Label: "Work", Email: "w@x", Active: true}, {Label: "Key", Active: true}, {Label: "Old"},
		}}, "signed in: Work (w@x), Key\n"},
		{client.AuthStatus{State: client.AuthUnknown}, ""},
	} {
		sa.st = c.st
		got := b.signedInLine(ctx)
		if (c.want == "" && got != "") || !strings.Contains(got, c.want) {
			t.Errorf("%v: got %q want %q", c.st.State, got, c.want)
		}
	}
	// Wired into !status.
	sa.st = client.AuthStatus{State: client.AuthUnauthenticated}
	b.SetController(&fakeCtrl{})
	if got := hb(b, "!status"); !strings.Contains(got, "signed in: no") {
		t.Fatalf("status: %s", got)
	}
}
