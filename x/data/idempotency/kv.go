package idempotency

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"sync"
	"time"
	"weak"

	kvstore "github.com/birdordev/plumego/store/kv"
)

// KVConfig configures the KV-backed idempotency provider.
//
// The provider serializes claim/complete/delete operations only within the
// current Go process for wrappers that share the same *store/kv.KVStore
// instance. It is not a distributed compare-and-set implementation; use the SQL
// provider when multiple service processes must coordinate idempotency claims.
type KVConfig struct {
	Prefix string
	Now    func() time.Time
}

// DefaultKVConfig returns the default KV-backed idempotency configuration.
func DefaultKVConfig() KVConfig {
	return KVConfig{
		Prefix: "idem:",
		Now:    time.Now,
	}
}

// KVStore stores idempotency records in the stable store/kv primitive.
//
// Atomicity is process-local: wrappers over the same underlying KVStore share a
// mutex, but separate processes or separate KVStore instances do not coordinate
// claims. Storage reads and writes honor cancellation. A canceled writer may
// wait for the shared lock, but checks cancellation before accessing storage.
type KVStore struct {
	store  *kvstore.KVStore
	prefix string
	now    func() time.Time
	mu     *sync.Mutex
}

var kvStoreLocks sync.Map

// NewKVStore creates a KV-backed idempotency provider.
//
// Multiple wrappers around the same store share one in-process lock, preserving
// PutIfAbsent/Complete/Delete sequencing inside this process.
func NewKVStore(store *kvstore.KVStore, cfg KVConfig) *KVStore {
	if cfg.Prefix == "" {
		cfg.Prefix = "idem:"
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &KVStore{
		store:  store,
		prefix: cfg.Prefix,
		now:    cfg.Now,
		mu:     kvStoreLock(store),
	}
}

// Get returns a miss for an expired record. Physical cleanup is left to the
// underlying store so a stale read cannot remove a newer claim.
func (s *KVStore) Get(ctx context.Context, key string) (Record, bool, error) {
	r, ok, err := s.read(ctx, key)
	r.Status = logicalStatus(r.Status)
	return r, ok, err
}

func (s *KVStore) read(ctx context.Context, key string) (Record, bool, error) {
	if s == nil || s.store == nil {
		return Record{}, false, ErrNotFound
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return Record{}, false, ErrInvalidKey
	}

	data, err := s.store.GetContext(ctx, s.key(key))
	if err != nil {
		if errors.Is(err, kvstore.ErrKeyNotFound) || errors.Is(err, kvstore.ErrKeyExpired) {
			return Record{}, false, nil
		}
		return Record{}, false, err
	}

	var record Record
	if err := json.Unmarshal(data, &record); err != nil {
		return Record{}, false, err
	}

	if s.isExpired(record) {
		return Record{}, false, nil
	}

	return record, true, nil
}

// PutIfAbsent reports true only when storage confirms a new record. When
// storage returns an error, callers can read back to resolve the outcome.
func (s *KVStore) PutIfAbsent(ctx context.Context, record Record) (bool, error) {
	if logicalStatus(record.Status) != record.Status {
		return false, ErrInvalidRecord
	}
	return s.insert(ctx, record)
}

func (s *KVStore) insert(ctx context.Context, record Record) (bool, error) {
	if s == nil || s.store == nil {
		return false, ErrNotFound
	}
	record.Key = strings.TrimSpace(record.Key)
	if record.Key == "" {
		return false, ErrInvalidKey
	}

	if s.isExpired(record) {
		return false, ErrExpired
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, found, err := s.Get(ctx, record.Key); err != nil {
		return false, err
	} else if found {
		return false, nil
	}

	now := s.now()
	if record.CreatedAt.IsZero() {
		record.CreatedAt = now
	}
	record.UpdatedAt = now
	if record.Status == "" {
		record.Status = StatusInProgress
	}

	if err := s.writeLocked(ctx, record.Key, record); err != nil {
		return false, err
	}
	return true, nil
}

func (s *KVStore) Complete(ctx context.Context, key string, response []byte) error {
	return s.complete(ctx, key, StatusInProgress, response)
}

func (s *KVStore) complete(ctx context.Context, key string, expected Status, response []byte) error {
	if s == nil || s.store == nil {
		return ErrNotFound
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return ErrInvalidKey
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	record, found, err := s.read(ctx, key)
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	if record.Status != expected {
		return ErrNotFound
	}
	if s.isExpired(record) {
		if err := s.store.DeleteContext(ctx, s.key(key)); err != nil {
			return errors.Join(ErrNotFound, ErrExpired, err)
		}
		return errors.Join(ErrNotFound, ErrExpired)
	}

	record.Status = StatusCompleted
	record.Response = response
	record.UpdatedAt = s.now()

	err = s.writeLocked(ctx, key, record)
	if errors.Is(err, ErrExpired) {
		return errors.Join(ErrNotFound, err)
	}
	return err
}

func (s *KVStore) Delete(ctx context.Context, key string) error {
	return s.remove(ctx, key, "")
}

func (s *KVStore) remove(ctx context.Context, key string, expected Status) error {
	if s == nil || s.store == nil {
		return ErrNotFound
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return ErrInvalidKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, found, err := s.read(ctx, key)
	if err != nil {
		return err
	}
	if !found || (expected != "" && record.Status != expected) || (expected == "" && logicalStatus(record.Status) != record.Status) {
		return ErrNotFound
	}
	err = s.store.DeleteContext(ctx, s.key(key))
	if errors.Is(err, kvstore.ErrKeyNotFound) || errors.Is(err, kvstore.ErrKeyExpired) {
		return errors.Join(ErrNotFound, err)
	}
	return err
}

func kvStoreLock(store *kvstore.KVStore) *sync.Mutex {
	if store == nil {
		return &sync.Mutex{}
	}
	// The registry must not keep a closed database alive. Weak keys retain
	// identity across collection, including when an address is reused.
	key := weak.Make(store)
	lock, loaded := kvStoreLocks.LoadOrStore(key, &sync.Mutex{})
	if !loaded {
		runtime.AddCleanup(store, func(k weak.Pointer[kvstore.KVStore]) {
			kvStoreLocks.Delete(k)
		}, key)
	}
	return lock.(*sync.Mutex)
}

func (s *KVStore) key(key string) string {
	return s.prefix + key
}

func (s *KVStore) isExpired(record Record) bool {
	if record.ExpiresAt.IsZero() {
		return false
	}
	return !record.ExpiresAt.After(s.now())
}

// writeLocked checks expiry after encoding. The KV engine treats a zero TTL
// as permanent, so only an unset deadline may use it.
func (s *KVStore) writeLocked(ctx context.Context, key string, record Record) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	var ttl time.Duration
	if !record.ExpiresAt.IsZero() {
		ttl = record.ExpiresAt.Sub(s.now())
		if ttl <= 0 {
			return ErrExpired
		}
	}
	return s.store.SetContext(ctx, s.key(key), data, ttl)
}
