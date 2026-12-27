package idempotency

import (
	"context"
	"errors"
	"testing"
	"time"

	kvstore "github.com/birdordev/plumego/store/kv"
)

func TestClaimOwnership(t *testing.T) {
	db, err := kvstore.NewKVStore(kvstore.DefaultConfig(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC()
	clock := func() time.Time { return now }
	sqlStore, _ := newSQLStore(t)
	sqlStore.now = clock
	type backend interface {
		ClaimStore
		Store
	}
	for name, s := range map[string]backend{"kv": NewKVStore(db, KVConfig{Now: clock}), "sql": sqlStore} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			r := Record{Key: " job ", RequestHash: "first", ExpiresAt: now.Add(time.Hour)}
			take := func() Claim {
				c, ok, err := s.Acquire(ctx, r)
				if err != nil || !ok {
					t.Fatalf("acquire: %t %v", ok, err)
				}
				return c
			}
			lost := func(err error) {
				t.Helper()
				if !errors.Is(err, ErrNotFound) {
					t.Fatalf("expected lost claim: %v", err)
				}
			}
			for _, hash := range []string{"first", "changed"} {
				old := take()
				now = r.ExpiresAt
				lost(s.CompleteClaim(ctx, old, nil))
				lost(s.ReleaseClaim(ctx, old))
				r.ExpiresAt = now.Add(time.Hour)
				r.RequestHash = hash
				current := take()
				duplicate, ok, err := s.Acquire(ctx, r)
				if err != nil || ok || duplicate != (Claim{}) {
					t.Fatal("duplicate received ownership", err)
				}
				lost(s.CompleteClaim(ctx, duplicate, nil))
				lost(s.ReleaseClaim(ctx, duplicate))
				lost(s.CompleteClaim(ctx, old, []byte("stale")))
				lost(s.ReleaseClaim(ctx, old))
				lost(s.Complete(ctx, "job", nil))
				lost(s.Delete(ctx, "job"))
				checkPendingClaim(t, s, current, hash)
				if err := s.ReleaseClaim(ctx, current); err != nil {
					t.Fatal(err)
				}
				next := take()
				lost(s.CompleteClaim(ctx, current, nil))
				lost(s.ReleaseClaim(ctx, current))
				if err := s.CompleteClaim(ctx, next, []byte("new")); err != nil {
					t.Fatal(err)
				}
				lost(s.CompleteClaim(ctx, next, nil))
				lost(s.ReleaseClaim(ctx, next))
				got, found, err := s.Get(ctx, "job")
				if err != nil || !found || got.Status != StatusCompleted || string(got.Response) != "new" {
					t.Fatal("missing replay", err)
				}
				if err := s.Delete(ctx, "job"); err != nil {
					t.Fatal(err)
				}
			}
			for _, bad := range []Record{{Key: r.Key, RequestHash: r.RequestHash}, {Key: r.Key, ExpiresAt: r.ExpiresAt}, {Key: r.Key, RequestHash: r.RequestHash, ExpiresAt: r.ExpiresAt, Status: StatusCompleted}} {
				if _, ok, err := s.Acquire(ctx, bad); ok || !errors.Is(err, ErrInvalidRecord) {
					t.Fatalf("invalid claim: %t %v", ok, err)
				}
			}
		})
	}
}

func checkPendingClaim(t *testing.T, s ClaimStore, current Claim, hash string) {
	t.Helper()
	ctx := t.Context()

	got, found, err := s.Get(ctx, "job")
	if err != nil || !found || got.RequestHash != hash || got.Status != StatusInProgress || got.Response != nil {
		t.Fatal("replacement changed", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	for _, err := range []error{s.ReleaseClaim(canceled, current), s.CompleteClaim(canceled, current, nil)} {
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel: %v", err)
		}
	}
}
