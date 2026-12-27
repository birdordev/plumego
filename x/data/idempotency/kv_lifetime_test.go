package idempotency

import (
	"runtime"
	"testing"
	"weak"

	kvstore "github.com/birdordev/plumego/store/kv"
)

func closedStore(t *testing.T) weak.Pointer[kvstore.KVStore] {
	t.Helper()
	base, err := kvstore.NewKVStore(kvstore.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	first := NewKVStore(base, KVConfig{})
	runtime.GC()
	if second := NewKVStore(base, KVConfig{}); first.mu != second.mu {
		t.Fatal("live wrappers lost common lock")
	}
	if err := base.Close(); err != nil {
		t.Fatal(err)
	}
	return weak.Make(base)
}

func TestKVWrapperLifetime(t *testing.T) {
	var refs []weak.Pointer[kvstore.KVStore]
	for batch := 1; batch <= 3; batch++ {
		for range 8 {
			refs = append(refs, closedStore(t))
		}
		runtime.GC()
		live := 0
		for _, ref := range refs {
			if ref.Value() != nil {
				live++
			}
		}
		t.Logf("batch=%d closed=%d retained=%d", batch, len(refs), live)
		if live != 0 {
			t.Errorf("closed stores retained: %d", live)
		}
	}
}

func BenchmarkKVSharedLock(b *testing.B) {
	db, err := kvstore.NewKVStore(kvstore.Config{DataDir: b.TempDir()})
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	b.ReportAllocs()
	b.ResetTimer()
	var completed int
	b.RunParallel(func(pb *testing.PB) {
		s := NewKVStore(db, KVConfig{})
		for pb.Next() {
			s.mu.Lock()
			completed++
			s.mu.Unlock()
		}
	})
	if completed != b.N {
		b.Fatalf("lost updates: got %d, want %d", completed, b.N)
	}
}
