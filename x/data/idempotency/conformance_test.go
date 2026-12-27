package idempotency

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	stable "github.com/birdordev/plumego/store/idempotency"
	kvstore "github.com/birdordev/plumego/store/kv"
)

func TestStoreSubstitution(t *testing.T) {
	now := time.Now().UTC()
	clock := func() time.Time { return now }
	db, err := kvstore.NewKVStore(kvstore.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sqlStore, _ := newSQLStore(t)
	sqlStore.now = clock
	kv := NewKVStore(db, KVConfig{Now: clock})
	for name, s := range map[string]stable.Store{"kv": kv, "sql": sqlStore} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			verifyClaimLifecycle(t, s)
			verifyCanonicalClaims(t, s)
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			if inserted, err := s.PutIfAbsent(canceled, Record{Key: "cancel"}); inserted || !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled: %t %v", inserted, err)
			}
			if _, ok, err := s.Get(ctx, "cancel"); ok || err != nil {
				t.Fatalf("canceled mutation: %t %v", ok, err)
			}
			record := Record{Key: "expires", ExpiresAt: now.Add(time.Hour)}
			if ok, err := s.PutIfAbsent(ctx, record); !ok || err != nil {
				t.Fatalf("claim: %t %v", ok, err)
			}
			now = record.ExpiresAt
			if _, ok, err := s.Get(ctx, "expires"); ok || err != nil {
				t.Fatalf("expiry: %t %v", ok, err)
			}
			if ok, err := s.PutIfAbsent(ctx, record); ok || !errors.Is(err, stable.ErrExpired) {
				t.Fatalf("expired claim: %t %v", ok, err)
			}
			if ok, err := s.PutIfAbsent(ctx, Record{Key: "expires"}); !ok || err != nil {
				t.Fatalf("reclaim: %t %v", ok, err)
			}
		})
	}
	if err := checkClaim(t.Context(), alwaysClaims{}); err == nil {
		t.Fatal("duplicate claim escaped contract")
	}
}

func verifyCanonicalClaims(t *testing.T, s stable.Store) {
	t.Helper()
	ctx := t.Context()
	if ok, err := s.PutIfAbsent(ctx, Record{Key: " \t\u2003"}); ok || !errors.Is(err, stable.ErrInvalidKey) {
		t.Fatalf("blank claim: inserted=%t err=%v", ok, err)
	}
	const key = "order  item"
	const padded = " order  item "
	for _, first := range []string{padded, key, "\u2003order  item\t"} {
		for i, input := range []string{first, padded, key} {
			ok, err := s.PutIfAbsent(ctx, Record{Key: input, RequestHash: "same"})
			if err != nil || ok != (i == 0) {
				t.Fatalf("claim %d: inserted=%t err=%v", i, ok, err)
			}
		}
		if err := s.Complete(ctx, padded, []byte("done")); err != nil {
			t.Fatal(err)
		}
		got, found, err := s.Get(ctx, key)
		if err != nil || !found || got.Key != key || got.Status != StatusCompleted || string(got.Response) != "done" {
			t.Fatalf("canonical replay: found=%t err=%v", found, err)
		}
		if err := s.Delete(ctx, padded); err != nil {
			t.Fatal(err)
		}
	}
}

func checkClaim(ctx context.Context, s stable.Store) error {
	for i, hash := range []string{"original", "different"} {
		ok, err := s.PutIfAbsent(ctx, Record{Key: "order", RequestHash: hash})
		if err != nil || ok != (i == 0) {
			return fmt.Errorf("claim %d: inserted=%t err=%v", i, ok, err)
		}
	}
	return nil
}

type alwaysClaims struct{ stable.Store }

func (alwaysClaims) PutIfAbsent(context.Context, Record) (bool, error) { return true, nil }

func verifyClaimLifecycle(t *testing.T, s stable.Store) {
	t.Helper()
	ctx := t.Context()
	if err := checkClaim(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := s.Complete(ctx, "order", []byte("paid")); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := s.Get(ctx, "order"); err != nil || !ok || got.Status != StatusCompleted || string(got.Response) != "paid" || got.RequestHash != "original" {
		t.Fatalf("replay: %+v %t %v", got, ok, err)
	}
	if err := s.Delete(ctx, "order"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, "order"); !errors.Is(err, stable.ErrNotFound) {
		t.Fatalf("delete missing: %v", err)
	}
	if _, _, err := s.Get(ctx, " "); !errors.Is(err, stable.ErrInvalidKey) {
		t.Fatalf("empty key: %v", err)
	}
}
