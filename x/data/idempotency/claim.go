package idempotency

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"strings"
)

// Claim identifies a single successful acquisition. Keep the handle local to
// its attempt. A duplicate acquisition never returns the current owner's handle.
type Claim struct {
	key        string
	generation Status
}

// ClaimStore fences completion and release across key reuse. Get exposes only
// the logical status. Expired, released or superseded handles return ErrNotFound.
type ClaimStore interface {
	Acquire(context.Context, Record) (Claim, bool, error)
	CompleteClaim(context.Context, Claim, []byte) error
	ReleaseClaim(context.Context, Claim) error
	Get(context.Context, string) (Record, bool, error)
}

var (
	_ ClaimStore = (*KVStore)(nil)
	_ ClaimStore = (*SQLStore)(nil)
)

// Only opted-in pending rows use a private physical status. This also keeps
// key-only Complete from matching them, including on older readers.
const claimPrefix = "c:"

func logicalStatus(status Status) Status {
	if strings.HasPrefix(string(status), claimPrefix) {
		return StatusInProgress
	}
	return status
}

func acquire(ctx context.Context, r Record, insert func(context.Context, Record) (bool, error)) (Claim, bool, error) {
	r.Key = strings.TrimSpace(r.Key)
	if r.Status == "" {
		r.Status = StatusInProgress
	}
	if err := ValidateRecord(r); err != nil {
		return Claim{}, false, err
	}
	if r.Status != StatusInProgress || r.Response != nil || r.ExpiresAt.IsZero() {
		return Claim{}, false, ErrInvalidRecord
	}
	// Keep the persisted width fixed at 28 ASCII characters.
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Claim{}, false, err
	}
	r.Status = Status(claimPrefix + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(id[:]))
	ok, err := insert(ctx, r)
	if !ok || err != nil {
		return Claim{}, false, err
	}
	return Claim{r.Key, r.Status}, true, nil
}

// Acquire inserts a pending claim with a required request hash and expiry.
func (s *KVStore) Acquire(ctx context.Context, r Record) (Claim, bool, error) {
	return acquire(ctx, r, s.insert)
}

// Acquire requires a status column that can store the private claim identifier.
func (s *SQLStore) Acquire(ctx context.Context, r Record) (Claim, bool, error) {
	return acquire(ctx, r, s.insert)
}

// CompleteClaim atomically checks the generation under the shared KV lock.
func (s *KVStore) CompleteClaim(ctx context.Context, c Claim, response []byte) error {
	if c.key == "" {
		return ErrNotFound
	}
	return s.complete(ctx, c.key, c.generation, response)
}

// CompleteClaim checks ownership, status and expiry in one conditional update.
func (s *SQLStore) CompleteClaim(ctx context.Context, c Claim, response []byte) error {
	if c.key == "" {
		return ErrNotFound
	}
	return s.complete(ctx, c.key, c.generation, response)
}

// ReleaseClaim discards only the supplied live pending claim.
func (s *KVStore) ReleaseClaim(ctx context.Context, c Claim) error {
	if c.key == "" {
		return ErrNotFound
	}
	return s.remove(ctx, c.key, c.generation)
}

// ReleaseClaim discards only the supplied live pending claim.
func (s *SQLStore) ReleaseClaim(ctx context.Context, c Claim) error {
	if c.key == "" {
		return ErrNotFound
	}
	return s.remove(ctx, c.key, c.generation)
}
