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

type FreshnessScopeBinding struct {
	FreshnessScopeKey
	ScheduleID, CredentialRevision int64
	ActivatedAt                    time.Time
}

const (
	freshnessFingerprintVersion        = "scope-v1:"
	freshnessBindingFingerprintVersion = "scope-binding-v1:"
)

func FreshnessScopeFingerprint(scopes []FreshnessScopeKey) (string, error) {
	keys := slices.Clone(scopes)
	slices.SortFunc(keys, compareFreshnessScopes)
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

func FreshnessScopeBindingFingerprint(scopes []FreshnessScopeBinding) (string, error) {
	bindings := slices.Clone(scopes)
	slices.SortFunc(bindings, func(a, b FreshnessScopeBinding) int {
		return compareFreshnessScopes(a.FreshnessScopeKey, b.FreshnessScopeKey)
	})
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	for i, binding := range bindings {
		key := binding.FreshnessScopeKey
		if key.Provider == "" || key.Account == "" || key.Kind == "" || binding.ScheduleID <= 0 ||
			binding.CredentialRevision <= 0 || binding.ActivatedAt.IsZero() || (i > 0 && key == bindings[i-1].FreshnessScopeKey) {
			return "", ErrInvalidQuery
		}
		if err := encodeFreshnessBinding(encoder, binding); err != nil {
			return "", err
		}
	}
	return freshnessBindingFingerprintVersion + hex.EncodeToString(hash.Sum(nil)), nil
}

func compareFreshnessScopes(a, b FreshnessScopeKey) int {
	return cmp.Or(cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.Account, b.Account),
		cmp.Compare(a.Region, b.Region), cmp.Compare(a.Kind, b.Kind))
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

func encodeFreshnessBinding(encoder *json.Encoder, binding FreshnessScopeBinding) error {
	return encoder.Encode([7]any{binding.Provider, binding.Account, binding.Region, binding.Kind,
		binding.ScheduleID, binding.CredentialRevision, binding.ActivatedAt.UTC()})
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
		var binding FreshnessScopeBinding
		if err := rows.Scan(&binding.Provider, &binding.Account, &binding.Region, &binding.Kind,
			&binding.ScheduleID, &binding.CredentialRevision, &binding.ActivatedAt); err != nil {
			return "", "", err
		}
		if err := encodeFreshnessScope(scopeEncoder, binding.FreshnessScopeKey); err != nil {
			return "", "", err
		}
		if err := encodeFreshnessBinding(bindingEncoder, binding); err != nil {
			return "", "", err
		}
	}
	if err := rows.Err(); err != nil {
		return "", "", err
	}
	return freshnessFingerprintVersion + hex.EncodeToString(scopeHash.Sum(nil)),
		freshnessBindingFingerprintVersion + hex.EncodeToString(bindingHash.Sum(nil)), nil
}
