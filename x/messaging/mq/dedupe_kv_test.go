package mq

import (
	"context"
	"errors"
	"os"
	"testing"
	"testing/synctest"
	"time"

	kvstore "github.com/birdordev/plumego/store/kv"
)

func TestKVDeduperLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir, err := os.MkdirTemp("", "plumego-mq-dedupe")
		if err != nil {
			t.Fatalf("temp dir: %v", err)
		}
		defer func() { _ = os.RemoveAll(dir) }()

		kv, err := kvstore.NewKVStore(kvstore.Config{DataDir: dir})
		if err != nil {
			t.Fatalf("kv store: %v", err)
		}
		defer func() { _ = kv.Close() }()

		deduper := NewKVDeduper(kv, KVDeduperConfig{
			Prefix:     "mq",
			DefaultTTL: time.Second,
		})

		key := "tenant-1:task-1"
		completed, err := deduper.IsCompleted(t.Context(), key)
		if err != nil {
			t.Fatalf("IsCompleted err: %v", err)
		}
		if completed {
			t.Fatalf("expected not completed")
		}

		if err := deduper.MarkCompleted(t.Context(), key, 0); err != nil {
			t.Fatalf("MarkCompleted: %v", err)
		}

		completed, err = deduper.IsCompleted(t.Context(), key)
		if err != nil {
			t.Fatalf("IsCompleted after mark: %v", err)
		}
		if !completed {
			t.Fatalf("expected completed")
		}

		time.Sleep(1200 * time.Millisecond)

		completed, err = deduper.IsCompleted(t.Context(), key)
		if err != nil {
			t.Fatalf("IsCompleted after ttl: %v", err)
		}
		if completed {
			t.Fatalf("expected expired entry")
		}
	})
}

func TestAcceptanceKVCompletionWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		kv, err := kvstore.NewKVStore(kvstore.Config{DataDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer kv.Close()
		d := NewKVDeduper(kv, KVDeduperConfig{DefaultTTL: time.Minute})
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := d.MarkCompleted(ctx, "one", 0); !errors.Is(err, context.Canceled) {
			t.Errorf("canceled mark: %v", err)
		}
		if ok, err := d.IsCompleted(ctx, "one"); ok || !errors.Is(err, context.Canceled) {
			t.Errorf("canceled lookup: %v, %v", ok, err)
		}
		if ok, err := d.IsCompleted(t.Context(), "one"); ok || err != nil {
			t.Errorf("canceled write persisted: %v, %v", ok, err)
		}
		if err := d.MarkCompleted(t.Context(), " one ", -1); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Second)
		if err := d.MarkCompleted(t.Context(), "one", time.Hour); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Second)
		if ok, err := d.IsCompleted(t.Context(), "one"); ok || err != nil {
			t.Errorf("duplicate extended the original window: %v, %v", ok, err)
		}
		if err := d.MarkCompleted(t.Context(), "one", time.Hour); err != nil {
			t.Fatal(err)
		}
		if ok, err := d.IsCompleted(t.Context(), "one"); !ok || err != nil {
			t.Errorf("reuse: %v, %v", ok, err)
		}
	})
}
