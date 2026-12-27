package mq

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/birdordev/plumego/x/data/idempotency"
)

// SQLDeduperConfig configures the SQL-backed task deduper.
type SQLDeduperConfig struct {
	Dialect     idempotency.Dialect
	Table       string
	Prefix      string
	DefaultTTL  time.Duration
	RequestHash string
	Now         func() time.Time
}

// SQLDeduper is a TaskDeduper backed by a SQL table (idempotency_keys by default).
type SQLDeduper struct {
	store       *idempotency.SQLStore
	prefix      string
	defaultTTL  time.Duration
	requestHash string
	now         func() time.Time
}

// NewSQLDeduper creates a SQL-backed deduper.
// It uses the idempotency_keys table by default.
func NewSQLDeduper(db *sql.DB, cfg SQLDeduperConfig) *SQLDeduper {
	idemCfg := idempotency.DefaultSQLConfig()
	if cfg.Dialect != "" {
		idemCfg.Dialect = cfg.Dialect
	}
	if strings.TrimSpace(cfg.Table) != "" {
		idemCfg.Table = strings.TrimSpace(cfg.Table)
	}
	if cfg.Now != nil {
		idemCfg.Now = cfg.Now
	}

	hash := strings.TrimSpace(cfg.RequestHash)
	if hash == "" {
		hash = "mq_task_dedupe"
	}

	return &SQLDeduper{
		store:       idempotency.NewSQLStore(db, idemCfg),
		prefix:      normalizePrefix(cfg.Prefix),
		defaultTTL:  completionTTL(cfg.DefaultTTL),
		requestHash: hash,
		now:         idemCfg.Now,
	}
}

// IsCompleted checks whether the key has already been processed.
func (d *SQLDeduper) IsCompleted(ctx context.Context, key string) (bool, error) {
	if d == nil || d.store == nil {
		return false, ErrNotInitialized
	}

	dedupeKey := completionKey(d.prefix, key)
	if dedupeKey == "" {
		return false, ErrInvalidConfig
	}

	rec, found, err := d.store.Get(ctx, dedupeKey)
	if err != nil || !found {
		return false, err
	}
	if rec.Key != dedupeKey || rec.RequestHash != d.requestHash || rec.Status != idempotency.StatusCompleted {
		return false, errCompletionConflict
	}
	return true, nil
}

// MarkCompleted marks the key as processed with a TTL.
func (d *SQLDeduper) MarkCompleted(ctx context.Context, key string, ttl time.Duration) error {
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

	now := d.now().UTC()
	record := idempotency.Record{
		Key:         dedupeKey,
		RequestHash: d.requestHash,
		Status:      idempotency.StatusCompleted,
		CreatedAt:   now,
		UpdatedAt:   now,
		ExpiresAt:   now.Add(ttl),
	}
	inserted, err := d.store.PutIfAbsent(ctx, record)
	if err != nil || inserted {
		return err
	}
	// A duplicate insert only establishes existence, not completion.
	done, err := d.IsCompleted(ctx, key)
	if err != nil {
		return err
	}
	if !done {
		return idempotency.ErrExpired
	}
	return nil
}
