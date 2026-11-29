package inventory

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/migrations"
)

type FreshnessScopeKey struct {
	Provider string `json:"provider"`
	Account  string `json:"account"`
	Region   string `json:"region"`
	Kind     string `json:"kind"`
}

const (
	freshnessFingerprintVersion        = "scope-v1:"
	freshnessBindingFingerprintVersion = "scope-binding-v1:"
)

func FreshnessScopeFingerprint(scopes []FreshnessScopeKey) (string, error) {
	keys := slices.Clone(scopes)
	slices.SortFunc(keys, func(a, b FreshnessScopeKey) int {
		return cmp.Or(cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.Account, b.Account),
			cmp.Compare(a.Region, b.Region), cmp.Compare(a.Kind, b.Kind))
	})
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	for i, key := range keys {
		if key.Provider == "" || key.Account == "" || key.Kind == "" || (i > 0 && key == keys[i-1]) {
			return "", ErrInvalidQuery
		}
		if err := encodeFreshnessScope(encoder, key); err != nil {
			return "", err
		}
	}
	return freshnessFingerprintVersion + hex.EncodeToString(hash.Sum(nil)), nil
}

func ValidFreshnessScopeFingerprint(value string) bool {
	return validFreshnessFingerprint(value, freshnessFingerprintVersion)
}

// ValidFreshnessScopeBindingFingerprint validates a versioned inventory binding digest.
func ValidFreshnessScopeBindingFingerprint(value string) bool {
	return validFreshnessFingerprint(value, freshnessBindingFingerprintVersion)
}

func validFreshnessFingerprint(value, prefix string) bool {
	digest, ok := strings.CutPrefix(value, prefix)
	if !ok || len(digest) != sha256.Size*2 || strings.ToLower(digest) != digest {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

func encodeFreshnessScope(encoder *json.Encoder, key FreshnessScopeKey) error {
	return encoder.Encode([4]string{key.Provider, key.Account, key.Region, key.Kind})
}

func readFreshnessFingerprints(ctx context.Context, tx *sql.Tx, args []any) (string, string, error) {
	// C collation matches Go byte ordering so that verifying the same manifest from different sites yields the same fingerprint.
	rows, err := tx.QueryContext(ctx, migrations.Freshness()+`
		SELECT provider,account_id,region,kind,schedule_id,credential_revision,scheduled_at FROM freshness
		ORDER BY provider COLLATE "C",account_id COLLATE "C",region COLLATE "C",kind COLLATE "C"`, args...)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = rows.Close() }()
	scopeHash, bindingHash := sha256.New(), sha256.New()
	scopeEncoder, bindingEncoder := json.NewEncoder(scopeHash), json.NewEncoder(bindingHash)
	for rows.Next() {
		var key FreshnessScopeKey
		var scheduleID, credentialRevision int64
		var activatedAt time.Time
		if err := rows.Scan(&key.Provider, &key.Account, &key.Region, &key.Kind, &scheduleID, &credentialRevision, &activatedAt); err != nil {
			return "", "", err
		}
		if err := encodeFreshnessScope(scopeEncoder, key); err != nil {
			return "", "", err
		}
		if err := bindingEncoder.Encode([7]any{key.Provider, key.Account, key.Region, key.Kind, scheduleID, credentialRevision, activatedAt.UTC()}); err != nil {
			return "", "", err
		}
	}
	if err := rows.Err(); err != nil {
		return "", "", err
	}
	return freshnessFingerprintVersion + hex.EncodeToString(scopeHash.Sum(nil)),
		freshnessBindingFingerprintVersion + hex.EncodeToString(bindingHash.Sum(nil)), nil
}
