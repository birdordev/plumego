package inventory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const CacheBackupsMigration = "0269_cache_backups"

var ErrCacheBackupsNotFound = errors.New("cache backup snapshot unavailable")
var ErrCacheBackupsChanged = errors.New("cache backup snapshot changed")

const currentCacheInventory = `s.kind='cache-instance' AND o.cache_instance IS NOT NULL
	AND o.removed_at IS NULL AND o.missing_generation IS NULL
	AND a.mode IN ('read_only','write_enabled') AND a.credential_revision=s.credential_revision
	AND a.remote_identity<>''`

const currentObservedCache = currentCacheInventory + " AND o.cache_instance->>'engine'='redis'"

const observedCacheJoin = ` FROM cmp_inventory_scopes AS s JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
	JOIN cmp_inventory_objects AS o USING (scope_id)`

const selectObservedCache = observedCacheJoin +
	" WHERE (s.tenant_id,s.account_id,s.region,o.external_id,a.credential_revision)=($1,$2,$3,$4,$5) AND " + currentObservedCache

const projectObservedCache = inventoryOwnershipJoins +
	" WHERE " + assetVisibility + " AND " + currentObservedCache + " AND (s.account_id,s.region,o.external_id)=($3,$4,$5)"

type CacheBackupPage struct {
	ObservedAt time.Time              `json:"observed_at"`
	Start      time.Time              `json:"window_start"`
	End        time.Time              `json:"window_end"`
	Backups    []provider.CacheBackup `json:"backups"`
	Total      int                    `json:"total"`
	NextOffset int                    `json:"next_offset,omitempty"`
}

func MigrateCacheBackups(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, CacheBackupsMigration)
}

func CheckCacheBackupTarget(ctx context.Context, tx *sql.Tx, actor identity.Scope, account, region, id string) error {
	var vendor string
	details := provider.CacheDetails{Engine: "redis"}
	err := tx.QueryRowContext(ctx, "SELECT a.provider,o.cache_instance->>'product'"+observedCacheJoin+projectObservedCache,
		actor.Tenant, actor.Project, account, region, id).Scan(&vendor, &details.Product)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrForbidden
	}
	if err != nil {
		return err
	}
	if !provider.ValidCacheBackupTarget(vendor, id, details) {
		return identity.ErrAccountInvalid
	}
	return nil
}

func (s Store) RefreshCacheBackups(ctx context.Context, key Key, id string, revision int64, reader provider.CacheBackupReader) error {
	publish, err := s.PrepareCacheBackups(ctx, key, id, revision, reader)
	if err != nil {
		return err
	}
	return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error { return publish(ctx, tx) })
}

func (s Store) PrepareCacheBackups(ctx context.Context, key Key, id string, revision int64,
	reader provider.CacheBackupReader,
) (func(context.Context, *sql.Tx) error, error) {
	if revision < 1 || key.Kind != provider.CacheInstance || !validBackupSnapshotScope(key.Tenant, key.Account, key.Region, id) {
		return nil, ErrInvalidQuery
	}
	var scopeID int64
	var parentObserved, started time.Time
	scope := provider.Scope{Kind: key.Kind, Region: key.Region}
	details := provider.CacheDetails{Engine: "redis"}
	err := s.db.QueryRowContext(ctx, "SELECT s.scope_id,a.provider,a.remote_identity,o.cache_instance->>'product',o.observed_at,clock_timestamp()"+selectObservedCache,
		key.Tenant, key.Account, key.Region, id, revision).Scan(&scopeID, &scope.Provider, &scope.RemoteIdentity, &details.Product, &parentObserved, &started)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrStale
	}
	if err != nil {
		return nil, err
	}
	if !provider.ValidCacheBackupTarget(scope.Provider, id, details) {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	end := started.UTC().Truncate(time.Minute)
	start := end.Add(-provider.CacheBackupWindow)
	backups, err := reader.ReadCacheBackups(ctx, scope, id, details, end)
	if err != nil {
		return nil, err
	}
	if err := provider.NormalizeCacheBackups(backups, end); err != nil {
		return nil, err
	}
	data, err := json.Marshal(backups)
	if err != nil {
		return nil, err
	}
	coveredAt, coveredUntil := cacheBackupCoverageProjection(backups, end)
	return func(ctx context.Context, tx *sql.Tx) error {
		var current int64
		err := tx.QueryRowContext(ctx, "SELECT s.scope_id"+selectObservedCache+`
			AND s.scope_id=$6 AND o.observed_at=$7 AND a.remote_identity=$8 AND a.provider=$9
			AND o.cache_instance->>'product'=$10 FOR SHARE OF a,s,o`,
			key.Tenant, key.Account, key.Region, id, revision, scopeID, parentObserved, scope.RemoteIdentity, scope.Provider, details.Product).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrStale
		}
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO cmp_cache_backups AS saved
			(scope_id,external_id,product,credential_revision,refresh_started_at,observed_at,window_start,window_end,backups,
				coverage_refresh_started_at,coverage_ready_at,coverage_expires_at)
			VALUES ($1,$2,$3,$4,$5,clock_timestamp(),$6,$7,$8::jsonb,$5,$9,$10)
			ON CONFLICT (scope_id,external_id) DO UPDATE SET product=EXCLUDED.product,credential_revision=EXCLUDED.credential_revision,
				refresh_started_at=EXCLUDED.refresh_started_at,observed_at=EXCLUDED.observed_at,window_start=EXCLUDED.window_start,
				window_end=EXCLUDED.window_end,backups=EXCLUDED.backups,coverage_refresh_started_at=EXCLUDED.coverage_refresh_started_at,
				coverage_ready_at=EXCLUDED.coverage_ready_at,coverage_expires_at=EXCLUDED.coverage_expires_at
			WHERE (saved.credential_revision,saved.refresh_started_at) < (EXCLUDED.credential_revision,EXCLUDED.refresh_started_at)`,
			scopeID, id, details.Product, revision, started, start, end, string(data), coveredAt, coveredUntil)
		return checkObservationWrite(result, err)
	}, nil
}

func cacheBackupCoverageProjection(backups []provider.CacheBackup, at time.Time) (started, expires *time.Time) {
	for _, backup := range backups {
		if backup.Status == "ready" && backup.Scope != "node" && (backup.Restorable == nil || *backup.Restorable) &&
			(backup.ExpiresAt == nil || backup.ExpiresAt.After(at)) && (backup.EndedAt == nil || !backup.EndedAt.After(at)) {
			return &backup.StartedAt, backup.ExpiresAt
		}
	}
	return nil, nil
}

func (s Store) ReadCacheBackups(ctx context.Context, token string, q BackupSnapshotQuery) (CacheBackupPage, error) {
	if !validBackupSnapshotScope(q.Tenant, q.Account, q.Region, q.ID) || !validConfigurationQueryValue(q.Project, 256) ||
		q.Offset < 0 || q.Offset > provider.MaxCacheBackups || q.Limit < 1 || q.Limit > 100 || (q.Offset > 0 && q.ObservedAt.IsZero()) {
		return CacheBackupPage{}, ErrInvalidQuery
	}
	var result CacheBackupPage
	err := s.readProject(ctx, token, Query{Tenant: q.Tenant, Project: q.Project}, func(tx *sql.Tx) error {
		var records []byte
		err := tx.QueryRowContext(ctx, backupPageColumns+observedCacheJoin+`
			JOIN cmp_cache_backups AS snapshot ON (snapshot.scope_id,snapshot.external_id)=(o.scope_id,o.external_id)
				AND snapshot.credential_revision=a.credential_revision AND snapshot.product=o.cache_instance->>'product'`+projectObservedCache,
			q.Tenant, q.Project, q.Account, q.Region, q.ID, q.Offset, q.Limit).
			Scan(&result.ObservedAt, &result.Start, &result.End, &result.Total, &records)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrCacheBackupsNotFound
		}
		if err != nil {
			return err
		}
		if !q.ObservedAt.IsZero() && !q.ObservedAt.Equal(result.ObservedAt) {
			return ErrCacheBackupsChanged
		}
		return json.Unmarshal(records, &result.Backups)
	})
	if err != nil {
		return CacheBackupPage{}, err
	}
	if end := q.Offset + len(result.Backups); end < result.Total {
		result.NextOffset = end
	}
	return result, nil
}
