package teleport

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/gravitational/teleport/lib/tbot/bot"
	"github.com/gravitational/teleport/lib/tbot/identity"
	"golang.org/x/crypto/ssh"
)

type testOutput struct {
	bot.OneShotService
	issue func() error
}

func (o testOutput) OneShot(context.Context) error { return o.issue() }

func TestRefreshDelegatedIdentity(t *testing.T) {
	c := &credentials{}
	set := func(login string) {
		c.SetOrUpdateFacade(&identity.Identity{SSHCert: &ssh.Certificate{ValidPrincipals: []string{"-teleport-internal-join", login}}})
	}
	set("previous")
	denied := errors.New("denied")
	c.output = testOutput{issue: func() error { return denied }}
	if _, err := c.refresh(t.Context()); !errors.Is(err, denied) {
		t.Fatal("failed issuance must not report success", err)
	}
	c.output = testOutput{issue: func() error { set("deploy"); return nil }}
	got, err := c.refresh(t.Context())
	if err != nil || !slices.Equal(got, []string{"deploy"}) {
		t.Fatal(got, err)
	}
}

func TestRejectInvalidProxy(t *testing.T) {
	for _, addr := range []string{"", "https://example.org:443", "example.org:65536", "example.org:0", "user@host:443"} {
		if _, err := Ping(t.Context(), addr); err == nil {
			t.Errorf("accepted %q", addr)
		}
	}
}

// A failed initial output leaves Ready open until the next automatic renewal.
func TestRefreshRecoversBeforeFirstOutput(t *testing.T) {
	ready := make(chan struct{})
	close(ready)
	c := &credentials{built: ready, identityReady: ready}
	c.output = testOutput{issue: func() error {
		c.SetOrUpdateFacade(&identity.Identity{SSHCert: &ssh.Certificate{ValidPrincipals: []string{"deploy"}}})
		return nil
	}}
	inst := &botInstance{creds: c, done: make(chan struct{})}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	got, err := inst.refresh(ctx)
	if err != nil || !slices.Equal(got, []string{"deploy"}) {
		t.Fatal(got, err)
	}
	select {
	case <-c.Ready():
	default:
		t.Fatal("deployment is still waiting for credentials")
	}
}
