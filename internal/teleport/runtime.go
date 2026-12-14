package teleport

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/certimate-go/certimate/internal/app"
	"github.com/certimate-go/certimate/internal/domain"
	xmaps "github.com/certimate-go/certimate/pkg/utils/maps"
	"github.com/gravitational/teleport/lib/tbot/bot/destination"
	"github.com/pocketbase/pocketbase/core"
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
	m.bindCleanup(app.GetApp())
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
	for id, pending := range m.removed {
		if pending {
			m.cleanupLocked(id)
		}
	}
	for id, inst := range m.bots {
		if !active[id] {
			inst.cancel()
			<-inst.done
			delete(m.bots, id)
		}
	}
}

func (m *Manager) removeAccess(r *core.Record) {
	if r.GetString("provider") != string(domain.AccessProviderTypeTeleport) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst := m.bots[r.Id]; inst != nil {
		inst.cancel()
		<-inst.done
		delete(m.bots, r.Id)
	}
	m.cleanupLocked(r.Id)
}

func (m *Manager) cleanupLocked(id string) {
	err := removeStorage(m.root, id)
	m.removed[id] = err != nil
	if err != nil {
		m.log.Error("Cannot remove Teleport Bot state; will retry", "access_id", id, "error", err)
	}
}

func removeStorage(root, id string) error {
	if root == "" || !accessIDPattern.MatchString(id) {
		return fmt.Errorf("invalid Teleport storage path")
	}
	path := filepath.Join(root, id)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("expected a Teleport Bot directory")
	}
	storage := &destination.Directory{Path: path}
	unlock, err := storage.TryLock()
	if err != nil {
		return err
	}
	defer unlock()
	return os.RemoveAll(path)
}

func (m *Manager) bindCleanup(db core.App) {
	db.OnRecordAfterUpdateSuccess(domain.CollectionNameAccess).BindFunc(func(e *core.RecordEvent) error {
		if !e.Record.GetDateTime("deleted").Time().IsZero() {
			m.removeAccess(e.Record)
		}
		return e.Next()
	})
	db.OnRecordAfterDeleteSuccess(domain.CollectionNameAccess).BindFunc(func(e *core.RecordEvent) error {
		m.removeAccess(e.Record)
		return e.Next()
	})
}
