package teleport

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/certimate-go/certimate/internal/app"
	"github.com/certimate-go/certimate/internal/domain"
	xmaps "github.com/certimate-go/certimate/pkg/utils/maps"
)

var (
	defaultManagerOnce sync.Once
	defaultManager     *Manager
)

func getDefaultManager() *Manager {
	defaultManagerOnce.Do(func() {
		defaultManager = NewManager(filepath.Join(app.GetApp().DataDir(), "teleport-bots"), app.GetLogger())
	})
	return defaultManager
}

func Connect(ctx context.Context, accessID string, accessConfig map[string]any) (*Client, error) {
	var cfg AccessConfig
	if err := xmaps.Populate(accessConfig, &cfg); err != nil {
		return nil, fmt.Errorf("read Teleport Access configuration: %w", err)
	}
	creds, err := getDefaultManager().Credentials(ctx, accessID, cfg)
	if err != nil {
		return nil, err
	}
	return NewClient(ctx, cfg.ProxyAddress, creds)
}

// Setup resumes renewal even when no workflows are scheduled.
func Setup() func() {
	app.GetApp().OnRecordCreateRequest(domain.CollectionNameAccess).BindFunc(validateProxy)
	app.GetApp().OnRecordUpdateRequest(domain.CollectionNameAccess).BindFunc(validateProxy)
	m := getDefaultManager()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			m.refresh()
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func() { cancel(); <-done; m.Close() }
}

func (m *Manager) refresh() {
	records, err := app.GetApp().FindRecordsByFilter(domain.CollectionNameAccess, `provider = "teleport"`, "", 0, 0)
	if err != nil {
		m.log.Error("Cannot load Teleport accesses", "error", err)
		return
	}
	active := make(map[string]bool)
	for _, r := range records {
		if !r.GetDateTime("deleted").Time().IsZero() {
			continue
		}
		var cfg AccessConfig
		if r.UnmarshalJSONField("config", &cfg) != nil {
			continue
		}
		if _, err := m.ensure(r.Id, cfg); err != nil {
			m.log.Warn("Cannot start Teleport Bot", "access_id", r.Id, "error", err)
			continue
		}
		active[r.Id] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, inst := range m.bots {
		if !active[id] {
			inst.cancel()
			<-inst.done
			delete(m.bots, id)
		}
	}
}
