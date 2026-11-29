package cmdb

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"
)

const removalFingerprintPrefix = "cmdb-removals-v1:"
const removalPreviewLimit = 50

var (
	ErrRemovalLimit       = errors.New("CMDB snapshot exceeds the approved removal limit")
	ErrRemovalFingerprint = errors.New("CMDB removal set or mirror generation differs from the approved fingerprint")
)

type RemovalPolicy struct {
	MaxRemovals *int64
	Fingerprint string
}

func (p RemovalPolicy) Valid() bool {
	return (p.MaxRemovals == nil || *p.MaxRemovals >= 0 && *p.MaxRemovals <= MaxAssets) &&
		(p.Fingerprint == "" || validRemovalFingerprint(p.Fingerprint))
}

func validRemovalFingerprint(value string) bool {
	digest, found := strings.CutPrefix(value, removalFingerprintPrefix)
	return found && validDigest(digest)
}

type AssetKey struct {
	Account string `json:"account"`
	Region  string `json:"region"`
	Kind    string `json:"kind"`
	ID      string `json:"id"`
}

type RemovalPreview struct {
	Project
	Summary
	CapturedAt     time.Time  `json:"captured_at"`
	BaseGeneration int64      `json:"base_generation,string"`
	Removals       int64      `json:"removals"`
	Fingerprint    string     `json:"removal_fingerprint"`
	Sample         []AssetKey `json:"removal_sample"`
}

func (s Store) preview(ctx context.Context, key MirrorKey, input io.Reader) (RemovalPreview, error) {
	var result RemovalPreview
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		m, summary, err := stageSnapshot(ctx, tx, key.Scope, input, sourceSnapshot)
		if err != nil {
			return err
		}
		var timestampValid bool
		var generation int64
		err = tx.QueryRowContext(ctx, `SELECT COALESCE(published_generation,0),
			(captured_at IS NULL OR captured_at<=$4) AND $4<=clock_timestamp()+interval '5 minutes'
			FROM (SELECT 1) AS anchor LEFT JOIN cmp_cmdb_mirrors AS mirror
			ON (mirror.source_url,mirror.tenant_id,mirror.project_id)=($1,$2,$3)`,
			key.Source, key.Scope.Tenant, key.Scope.Project, m.CapturedAt).Scan(&generation, &timestampValid)
		if err != nil {
			return err
		}
		if !timestampValid {
			return ErrStaleSnapshot
		}
		result, err = scanRemovals(ctx, tx, key, generation, true)
		result.Summary, result.CapturedAt = summary, m.CapturedAt.UTC()
		return err
	})
	if err != nil {
		return RemovalPreview{}, err
	}
	return result, nil
}

func verifyRemovals(ctx context.Context, tx *sql.Tx, key MirrorKey, receipt Receipt, policy RemovalPolicy) error {
	var base int64
	err := tx.QueryRowContext(ctx, `SELECT published_generation FROM cmp_cmdb_mirrors
		WHERE (source_url,tenant_id,project_id)=($1,$2,$3) AND issued_generation=$4 AND published_generation<$4
		  AND (captured_at IS NULL OR captured_at<=$5) AND $5<=clock_timestamp()+interval '5 minutes'
		FOR UPDATE`, key.Source, key.Scope.Tenant, key.Scope.Project, receipt.Generation, receipt.CapturedAt).Scan(&base)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrStaleSnapshot
	}
	if err != nil {
		return err
	}
	if policy.Fingerprint == "" {
		var count int64
		err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (
			SELECT 1 FROM cmp_cmdb_assets AS mirrored WHERE `+missingStagedAsset+` LIMIT $4) AS removals`,
			key.Source, key.Scope.Tenant, key.Scope.Project, *policy.MaxRemovals+1).Scan(&count)
		if err == nil && count > *policy.MaxRemovals {
			return ErrRemovalLimit
		}
		return err
	}
	preview, err := scanRemovals(ctx, tx, key, base, false)
	if err != nil {
		return err
	}
	if policy.MaxRemovals != nil && preview.Removals > *policy.MaxRemovals {
		return ErrRemovalLimit
	}
	if preview.Fingerprint != policy.Fingerprint {
		return ErrRemovalFingerprint
	}
	return nil
}

func scanRemovals(ctx context.Context, tx *sql.Tx, key MirrorKey, base int64, sample bool) (result RemovalPreview, retErr error) {
	rows, err := tx.QueryContext(ctx, `SELECT mirrored.account_id,mirrored.region,mirrored.kind,mirrored.asset_id
		FROM cmp_cmdb_assets AS mirrored WHERE `+missingStagedAsset+
		` ORDER BY mirrored.account_id COLLATE "C",mirrored.region COLLATE "C",mirrored.kind COLLATE "C",mirrored.asset_id COLLATE "C"`,
		key.Source, key.Scope.Tenant, key.Scope.Project)
	if err != nil {
		return result, err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	result = RemovalPreview{Project: key.Scope, BaseGeneration: base}
	if sample {
		result.Sample = make([]AssetKey, 0, removalPreviewLimit)
	}
	digest := sha256.New()
	_, _ = io.WriteString(digest, removalFingerprintPrefix)
	encode := json.NewEncoder(digest)
	if err := encode.Encode([]any{key.Source, key.Scope.Tenant, key.Scope.Project, base}); err != nil {
		return result, err
	}
	for rows.Next() {
		var asset AssetKey
		if err := rows.Scan(&asset.Account, &asset.Region, &asset.Kind, &asset.ID); err != nil {
			return result, err
		}
		if err := encode.Encode(asset); err != nil {
			return result, err
		}
		result.Removals++
		if sample && len(result.Sample) < removalPreviewLimit {
			result.Sample = append(result.Sample, asset)
		}
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	result.Fingerprint = removalFingerprintPrefix + hex.EncodeToString(digest.Sum(nil))
	return result, nil
}
