package teleport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/pocketbase/pocketbase/core"
	_ "github.com/pocketbase/pocketbase/migrations"
)

func TestRemoveAccess(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root, nil)
	defer m.Close()
	path := filepath.Join(root, "access1")
	for _, id := range []string{"access1", "access2"} {
		dir := filepath.Join(root, id)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "identity"), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r := core.NewRecord(core.NewBaseCollection("access"))
	r.Id = "access1"
	r.Set("provider", "ssh")
	m.removeAccess(r)
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	m.bots[r.Id] = &botInstance{cancel: cancel, done: done}
	go func() {
		defer close(done)
		<-ctx.Done()
		if _, err := os.Stat(path); err != nil {
			t.Error("removed before shutdown")
		}
	}()
	r.Set("provider", "teleport")
	m.removeAccess(r)
	m.removeAccess(r)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("directory still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "access2", "identity")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ensure(r.Id, AccessConfig{ProxyAddress: "localhost:443", JoinToken: "unused"}); err == nil {
		t.Fatal("stale request restarted Bot")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("stale request recreated directory")
	}
}

func TestRejectUnsafeCleanup(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"", ".", "..", "../other", "a/b"} {
		if removeStorage(root, id) == nil {
			t.Fatalf("accepted %q", id)
		}
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "link")); err != nil {
		t.Skip(err)
	}
	if removeStorage(root, "link") == nil {
		t.Fatal("accepted symlink")
	}
}

func TestCleanupAfterCommit(t *testing.T) {
	db := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
	if err := db.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	defer db.ResetBootstrapState()
	c := core.NewBaseCollection("access")
	c.Fields.Add(&core.TextField{Name: "provider"}, &core.DateField{Name: "deleted"})
	if err := db.Save(c); err != nil {
		t.Fatal(err)
	}
	m := NewManager(t.TempDir(), nil)
	defer m.Close()
	m.bindCleanup(db)
	var ids []string
	for range 2 {
		r := core.NewRecord(c)
		r.Set("provider", "teleport")
		if err := db.Save(r); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.Id)
		if err := os.Mkdir(filepath.Join(m.root, r.Id), 0700); err != nil {
			t.Fatal(err)
		}
	}
	rollback := errors.New("rollback")
	batch := func(result error) error {
		return db.RunInTransaction(func(tx core.App) error {
			for _, id := range ids {
				r, err := tx.FindRecordById("access", id)
				if err != nil {
					return err
				}
				r.Set("deleted", "2026-01-01 00:00:00.000Z")
				if err := tx.Save(r); err != nil {
					return err
				}
				if _, err := os.Stat(filepath.Join(m.root, id)); err != nil {
					return err
				}
			}
			return result
		})
	}
	if err := batch(rollback); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if err := batch(nil); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if _, err := os.Stat(filepath.Join(m.root, id)); !os.IsNotExist(err) {
			t.Fatalf("expected removal after commit: %v", err)
		}
	}
}
