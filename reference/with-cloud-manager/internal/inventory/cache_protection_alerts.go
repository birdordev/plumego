package inventory

import (
	"context"
	"database/sql"

	"with-cloud-manager/migrations"
)

const cacheProtectionAlertBase = `WITH limits AS (
	SELECT transaction_timestamp()-make_interval(secs=>$3::integer) AS observed_after,
		transaction_timestamp()-make_interval(secs=>$3::integer) AS evidence_after
), visible AS (
	SELECT ` + cacheProtectionColumns + `
	FROM cmp_inventory_schedules AS bs
	JOIN cmp_inventory_scopes AS s ON (s.tenant_id,s.account_id,s.region)=(bs.tenant_id,bs.account_id,bs.region)
		AND s.kind='cache-instance'
	JOIN cmp_inventory_objects AS o ON (o.scope_id,o.external_id)=(s.scope_id,bs.target_id)
	JOIN cmp_cloud_accounts AS a ON (a.tenant_id,a.account_id)=(s.tenant_id,s.account_id)` +
	cacheProtectionSnapshot + directInventoryOwnershipJoins + `
	WHERE bs.tenant_id=$1 AND bs.enabled AND bs.kind='cache-backups'
		AND o.removed_at IS NULL AND o.cache_instance IS NOT NULL
		AND a.provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs') AND (` + projectedOwner + `)=$2
)`

func EvaluateCacheProtectionAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, cacheProtectionAlertBase+migrations.CacheProtectionPosture()+migrations.CacheProtectionAlerts(),
		tenant, project, DefaultProtectionWindow)
	return err
}
