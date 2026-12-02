package inventory

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/migrations"
)

const CacheProtectionMigration = "0270_cache_protection"

func MigrateCacheProtection(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, CacheProtectionMigration)
}

type CacheProtectionSummary struct {
	Total                int64            `json:"total"`
	InventoryUnavailable int64            `json:"inventory_unavailable"`
	RefreshFailed        int64            `json:"refresh_failed"`
	Backups              ProtectionCounts `json:"backups"`
}

type CacheProtectionItem struct {
	ID                 string             `json:"id"`
	Name               string             `json:"name"`
	Account            string             `json:"account"`
	Region             string             `json:"region"`
	Provider           string             `json:"provider"`
	Product            string             `json:"product"`
	Engine             string             `json:"engine"`
	InventoryAvailable bool               `json:"inventory_available"`
	Backups            ProtectionEvidence `json:"backups"`
}

type CacheProtectionReport struct {
	AsOf    time.Time              `json:"as_of"`
	Window  int                    `json:"window_seconds"`
	MaxAge  int                    `json:"max_age_seconds"`
	Summary CacheProtectionSummary `json:"summary"`
	Items   []CacheProtectionItem  `json:"items"`
	Next    string                 `json:"next,omitempty"`
}

const cacheProtectionColumns = `o.external_id AS id,o.name,s.account_id AS account,s.region,a.provider,
	o.cache_instance->>'product' AS product,o.cache_instance->>'engine' AS engine,
	COALESCE((` + currentCacheInventory + `),false) AS inventory_available,
	COALESCE(o.external_id ~ '^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$' AND o.cache_instance->>'engine'='redis' AND
		CASE a.provider WHEN 'tencent-cvm' THEN o.cache_instance->>'product'='tencent-redis'
			WHEN 'alibaba-ecs' THEN o.cache_instance->>'product'='alibaba-tair'
			WHEN 'huawei-ecs' THEN o.cache_instance->>'product'='huawei-dcs'
			ELSE false END,false) AS backup_supported,
	b.observed_at AS backup_observed_at,b.backups,b.window_end,b.refresh_started_at,
	b.coverage_refresh_started_at,b.coverage_ready_at,b.coverage_expires_at,bs.enabled AS backup_schedule,
	bs.last_outcome AS schedule_outcome,bs.last_finished_at AS schedule_finish,` + cacheVerifiedRefresh

// 旧控制器可能在没有当前凭据证据的情况下更新完成时间。
const cacheVerifiedRefresh = `((bs.last_outcome='success' AND
		bs.last_verified_success_at=bs.last_finished_at AND bs.last_verified_success_revision=a.credential_revision)
		OR (bs.last_outcome IN ('failure','throttled') AND
		bs.last_verified_failure_at=bs.last_finished_at AND bs.last_verified_failure_revision=a.credential_revision))
		AS refresh_verified`

const cacheProtectionSnapshot = `
	LEFT JOIN cmp_cache_backups AS b ON (b.scope_id,b.external_id)=(s.scope_id,o.external_id)
		AND b.credential_revision=a.credential_revision AND b.product=o.cache_instance->>'product'`

const cacheProtectionBase = `WITH limits AS (
	SELECT transaction_timestamp()-make_interval(secs=>$6::integer) AS observed_after,
		transaction_timestamp()-make_interval(secs=>$7::integer) AS evidence_after
), visible AS (
	SELECT ` + cacheProtectionColumns + observedCacheJoin + cacheProtectionSnapshot + `
	LEFT JOIN cmp_inventory_schedules AS bs ON
		(bs.tenant_id,bs.account_id,bs.region,bs.kind,bs.target_id)=(s.tenant_id,s.account_id,s.region,'cache-backups',o.external_id)
		AND a.project_id=$2` + directInventoryOwnershipJoins + `
	WHERE s.tenant_id=$1 AND s.kind='cache-instance' AND o.removed_at IS NULL AND o.cache_instance IS NOT NULL
		AND a.provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs') AND (` + directAssetVisibility + `)
		AND ($3='' OR a.provider=$3) AND ($4='' OR s.account_id=$4) AND ($5='' OR s.region=$5)
)`

func (s Store) CacheProtection(ctx context.Context, token string, query ProtectionQuery) (CacheProtectionReport, error) {
	account, region, id, err := query.position()
	if err != nil || query.Finding == "recovery_attention" {
		return CacheProtectionReport{}, ErrInvalidQuery
	}
	report := CacheProtectionReport{Window: query.Window, MaxAge: query.MaxAge}
	var summary, items []byte
	err = s.readProject(ctx, token, Query{Tenant: query.Tenant, Project: query.Project}, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, cacheProtectionBase+migrations.CacheProtectionPosture()+migrations.CacheProtection(),
			query.Tenant, query.Project, query.Provider, query.Account, query.Region, query.Window, query.MaxAge,
			query.Finding, account, region, id, query.Limit+1).Scan(&report.AsOf, &summary, &items)
	})
	if err != nil {
		return CacheProtectionReport{}, err
	}
	if err := json.Unmarshal(summary, &report.Summary); err != nil {
		return CacheProtectionReport{}, err
	}
	if err := json.Unmarshal(items, &report.Items); err != nil {
		return CacheProtectionReport{}, err
	}
	if len(report.Items) > query.Limit {
		report.Items = report.Items[:query.Limit]
		last := report.Items[query.Limit-1]
		report.Next = last.Account + "/" + last.Region + "/" + last.ID
	}
	return report, nil
}
