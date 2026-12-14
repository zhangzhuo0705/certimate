package teleport

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/certimate-go/certimate/internal/domain"
	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/lib/tbot/bot"
	"github.com/gravitational/teleport/lib/tbot/bot/connection"
	"github.com/gravitational/teleport/lib/tbot/bot/destination"
	"github.com/gravitational/teleport/lib/tbot/bot/onboarding"
	"github.com/gravitational/teleport/lib/tbot/services/clientcredentials"
)

// AccessConfig is stored with a Certimate Access record. Each Access has one Bot
// identity, independent of its deployment targets.
type AccessConfig = domain.AccessConfigForTeleport

type botInstance struct {
	config AccessConfig
	creds  *credentials
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

type Manager struct {
	closed  bool
	removed map[string]bool // deleted Access IDs; true while disk cleanup is pending
	mu      sync.Mutex
	bots    map[string]*botInstance
	root    string
	log     *slog.Logger
}

var accessIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func NewManager(storageRoot string, log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	return &Manager{removed: make(map[string]bool), bots: make(map[string]*botInstance), root: storageRoot, log: log}
}

// Credentials starts a single embedded Bot per Access and waits for its first
// renewable client credential. The storage directory must be on durable storage.
func (m *Manager) Credentials(ctx context.Context, accessID string, cfg AccessConfig) (*credentials, error) {
	inst, err := m.ensure(accessID, cfg)
	if err != nil {
		return nil, err
	}
	timer := time.NewTimer(45 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, fmt.Errorf("Teleport Bot did not become ready within 45s")
	case <-inst.done:
	case <-inst.creds.Ready():
		select {
		case <-inst.done:
		default:
			return inst.creds, nil
		}
	}
	return nil, fmt.Errorf("Teleport Bot stopped: %w", inst.err)
}

func (m *Manager) ensure(id string, cfg AccessConfig) (*botInstance, error) {
	host, port, err := net.SplitHostPort(cfg.ProxyAddress)
	if !accessIDPattern.MatchString(id) || m.root == "" || err != nil || host == "" || port == "" || strings.ContainsAny(cfg.JoinToken, "/\\") || strings.TrimSpace(cfg.JoinToken) == "" {
		return nil, fmt.Errorf("invalid Teleport Access, proxy host:port or literal join token")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, context.Canceled
	}
	// A workflow or refresh may still hold a pre-deletion snapshot.
	if _, deleted := m.removed[id]; deleted {
		return nil, fmt.Errorf("Teleport Access has been deleted")
	}
	if old := m.bots[id]; old != nil {
		select {
		case <-old.done:
		default:
			if old.config.ProxyAddress == cfg.ProxyAddress && old.config.JoinToken == cfg.JoinToken && slices.Equal(old.config.CAPins, cfg.CAPins) {
				return old, nil
			}
			old.cancel()
			<-old.done
		}
		delete(m.bots, id)
	}
	inst, err := m.start(id, cfg)
	if err == nil {
		m.bots[id] = inst
	}
	return inst, err
}

func (m *Manager) start(accessID string, cfg AccessConfig) (*botInstance, error) {
	storage := &destination.Directory{Path: filepath.Join(m.root, accessID)}
	if err := storage.CheckAndSetDefaults(); err != nil {
		return nil, fmt.Errorf("configure Teleport Bot storage: %w", err)
	}
	if err := storage.Init(context.Background(), nil); err != nil {
		return nil, fmt.Errorf("initialize Teleport Bot storage: %w", err)
	}
	unlock, err := storage.TryLock()
	if err != nil {
		return nil, fmt.Errorf("Teleport Bot state is already in use (one renewer is allowed per Access): %w", err)
	}

	creds := &credentials{built: make(chan struct{})}
	creds.Name = "certimate-ssh"
	output := clientcredentials.ServiceBuilder(&creds.UnstableConfig, bot.DefaultCredentialLifetime)
	builder := bot.NewServiceBuilder(clientcredentials.ServiceType, creds.Name, func(deps bot.ServiceDependencies) (bot.Service, error) {
		creds.generator = deps.IdentityGenerator
		creds.auth = deps.Client
		svc, err := output.Build(deps)
		if err != nil {
			return nil, err
		}
		var ok bool
		creds.output, ok = svc.(bot.OneShotService)
		if !ok {
			return nil, fmt.Errorf("Teleport credential service does not support refresh")
		}
		creds.identityReady = deps.BotIdentityReadyCh
		close(creds.built)
		return svc, nil
	})
	botConfig := bot.Config{
		Kind: bot.KindTbot,
		Connection: connection.Config{
			Address:     cfg.ProxyAddress,
			AddressKind: connection.AddressKindProxy,
		},
		Onboarding: onboarding.Config{
			TokenValue: cfg.JoinToken,
			JoinMethod: types.JoinMethodToken,
			CAPins:     cfg.CAPins,
		},
		InternalStorage: storage,
		Services:        []bot.ServiceBuilder{builder},
		Logger:          m.log.With("teleport_access_id", accessID),
	}
	b, err := bot.New(botConfig)
	if err != nil {
		_ = unlock()
		return nil, fmt.Errorf("initialize Teleport Bot: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	inst := &botInstance{config: cfg, creds: creds, cancel: cancel, done: make(chan struct{})}
	go func() {
		inst.err = b.Run(ctx)
		if ctx.Err() == nil {
			m.log.Error("Teleport Bot exited", "access_id", accessID)
		}
		_ = unlock()
		close(inst.done)
	}()
	return inst, nil
}

func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for _, inst := range m.bots {
		inst.cancel()
	}
	for _, inst := range m.bots {
		<-inst.done
	}
}
