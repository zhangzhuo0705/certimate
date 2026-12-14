package teleport

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/gravitational/teleport/lib/tbot/bot/destination"
)

func TestExclusiveStorage(t *testing.T) {
	root := t.TempDir()
	dir := &destination.Directory{Path: filepath.Join(root, "access1")}
	if err := dir.CheckAndSetDefaults(); err != nil {
		t.Fatal(err)
	}
	if err := dir.Init(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	unlock, err := dir.TryLock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := removeStorage(root, "access1"); err == nil {
		t.Fatal("removed locked storage")
	}
	m := NewManager(root, nil)
	defer m.Close()
	cfg := AccessConfig{ProxyAddress: "localhost:443", JoinToken: "unused"}
	if _, err = m.ensure("access1", cfg); err == nil {
		t.Fatal("second renewer acquired storage")
	}
}

func TestShutdownCancelsWaiters(t *testing.T) {
	m := NewManager(t.TempDir(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m.bots["a"] = &botInstance{cancel: cancel, done: done}
	go func() { <-ctx.Done(); close(done) }()
	m.Close()
	select {
	case <-done:
	default:
		t.Fatal("shutdown returned before releasing storage")
	}
	if _, err := m.ensure("a", AccessConfig{ProxyAddress: "localhost:443", JoinToken: "unused"}); err != context.Canceled {
		t.Fatalf("unexpected start after shutdown: %v", err)
	}
}
