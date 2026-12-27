package mq

import (
	"context"
	"errors"
	"strings"
	"time"

	kvstore "github.com/birdordev/plumego/store/kv"
)

// KVDeduperConfig configures the KV-backed task deduper.
type KVDeduperConfig struct {
	Prefix     string
	DefaultTTL time.Duration
}

// KVDeduper is a TaskDeduper backed by store/kv with TTL-based entries.
type KVDeduper struct {
	store      *kvstore.KVStore
	prefix     string
	defaultTTL time.Duration
	writer     chan struct{}
}

// NewKVDeduper creates a KV-backed deduper.
// Share one instance per store and prefix to serialize concurrent marks.
// If DefaultTTL is not set, it defaults to 24 hours.
func NewKVDeduper(store *kvstore.KVStore, cfg KVDeduperConfig) *KVDeduper {
	return &KVDeduper{
		store:      store,
		prefix:     normalizePrefix(cfg.Prefix),
		defaultTTL: completionTTL(cfg.DefaultTTL),
		writer:     make(chan struct{}, 1),
	}
}

// IsCompleted checks whether the key has already been processed.
func (d *KVDeduper) IsCompleted(ctx context.Context, key string) (bool, error) {
	if d == nil || d.store == nil {
		return false, ErrNotInitialized
	}

	dedupeKey := completionKey(d.prefix, key)
	if dedupeKey == "" {
		return false, ErrInvalidConfig
	}

	return d.lookup(ctx, dedupeKey)
}

func (d *KVDeduper) lookup(ctx context.Context, key string) (bool, error) {
	value, err := d.store.GetContext(ctx, key)
	if err == nil {
		if len(value) != 1 || value[0] != 1 {
			return false, errCompletionConflict
		}
		return true, nil
	}
	if errors.Is(err, kvstore.ErrKeyNotFound) || errors.Is(err, kvstore.ErrKeyExpired) {
		return false, nil
	}
	return false, err
}

// MarkCompleted marks the key as processed with a TTL.
func (d *KVDeduper) MarkCompleted(ctx context.Context, key string, ttl time.Duration) error {
	if d == nil || d.store == nil {
		return ErrNotInitialized
	}

	dedupeKey := completionKey(d.prefix, key)
	if dedupeKey == "" {
		return ErrInvalidConfig
	}

	if ttl <= 0 {
		ttl = d.defaultTTL
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case d.writer <- struct{}{}:
		defer func() { <-d.writer }()
	}
	if done, err := d.lookup(ctx, dedupeKey); err != nil || done {
		return err
	}
	return d.store.SetContext(ctx, dedupeKey, []byte{1}, ttl)
}

func normalizePrefix(prefix string) string {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return ""
	}
	if strings.HasSuffix(prefix, ":") {
		return prefix
	}
	return prefix + ":"
}
