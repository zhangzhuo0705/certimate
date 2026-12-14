package teleport

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/gravitational/teleport/api/client/webclient"
	"github.com/pocketbase/pocketbase/core"

	"github.com/certimate-go/certimate/internal/domain"
	xmaps "github.com/certimate-go/certimate/pkg/utils/maps"
)

const AccessTimeout = 10 * time.Second

// Ping never starts a Bot or sends a join token.
func Ping(ctx context.Context, address string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	n, parseErr := strconv.ParseUint(port, 10, 16)
	if err != nil || parseErr != nil || n == 0 || host == "" || strings.ContainsAny(host, " /?#@\\") {
		return "", fmt.Errorf("expected Teleport Proxy host:port")
	}
	ctx, cancel := context.WithTimeout(ctx, AccessTimeout)
	defer cancel()
	pong, err := webclient.Ping(&webclient.Config{Context: ctx, ProxyAddr: address, Timeout: AccessTimeout})
	if err != nil {
		return "", fmt.Errorf("Teleport Proxy %s: %w", address, err)
	}
	if pong.ClusterName == "" || pong.ServerVersion == "" {
		return "", fmt.Errorf("invalid Teleport Proxy response from %s", address)
	}
	return pong.ClusterName, nil
}

func validateProxy(e *core.RecordRequestEvent) error {
	r := e.Record
	if r.GetString("provider") != string(domain.AccessProviderTypeTeleport) || !r.GetDateTime("deleted").Time().IsZero() {
		return e.Next()
	}
	var cfg AccessConfig
	if r.UnmarshalJSONField("config", &cfg) != nil || strings.TrimSpace(cfg.JoinToken) == "" || strings.ContainsAny(cfg.JoinToken, "/\\") {
		return e.BadRequestError("Invalid Teleport Bot configuration", nil)
	}
	if _, err := Ping(e.Request.Context(), cfg.ProxyAddress); err != nil {
		return e.BadRequestError(err.Error(), nil)
	}
	return e.Next()
}

// Refresh only reissues the delegated credentials. The internal identity keeps
// its existing renewal loop, storage lock and generation counter.
func Refresh(ctx context.Context, id string, config map[string]any) ([]string, error) {
	var cfg AccessConfig
	if err := xmaps.Populate(config, &cfg); err != nil {
		return nil, err
	}
	inst, err := getDefaultManager().ensure(id, cfg)
	if err != nil {
		return nil, err
	}
	return inst.refresh(ctx)
}

// Only the internal Bot identity is needed to issue a new output. Waiting for
// the previous output to succeed would prevent recovery after a failed renewal.
func (inst *botInstance) refresh(ctx context.Context) ([]string, error) {
	for step := 0; step < 2; step++ {
		var ready <-chan struct{} = inst.creds.built
		if step == 1 {
			ready = inst.creds.identityReady
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("Teleport Bot identity not ready, check Proxy DNS and Auth Service: %w", ctx.Err())
		case <-inst.done:
			return nil, fmt.Errorf("Teleport Bot stopped: %w", inst.err)
		case <-ready:
		}
	}
	return inst.creds.refresh(ctx)
}

func (creds *credentials) refresh(ctx context.Context) ([]string, error) {
	if !creds.refreshMu.TryLock() {
		return nil, fmt.Errorf("Teleport refresh already in progress")
	}
	defer creds.refreshMu.Unlock()
	if err := creds.output.OneShot(ctx); err != nil {
		return nil, fmt.Errorf("refresh Teleport credentials: %w", err)
	}
	f, err := creds.Facade()
	if err != nil {
		return nil, err
	}
	logins := []string{}
	for _, login := range f.Get().SSHCert.ValidPrincipals {
		if !strings.HasPrefix(login, "-teleport-") {
			logins = append(logins, login)
		}
	}
	return logins, nil
}
