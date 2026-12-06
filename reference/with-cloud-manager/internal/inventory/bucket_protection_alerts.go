package inventory

import (
	"context"
	"database/sql"

	"with-cloud-manager/migrations"
)

const bucketProtectionAlertBase = `WITH observations AS (
	SELECT s.account_id,
		CASE schedule.kind WHEN 'object-bucket-encryption' THEN 'bucket_encryption_unconfigured'
			 WHEN 'object-bucket-versioning' THEN 'bucket_versioning_inactive'
			 WHEN 'object-bucket-acl' THEN 'bucket_acl_public'
			 WHEN 'object-bucket-replication' THEN 'bucket_replication_not_active'
			 WHEN 'object-bucket-lifecycle' THEN 'bucket_lifecycle_expiration_configured'
			 WHEN 'object-bucket-retention' THEN 'bucket_retention_incomplete'
			 WHEN 'object-bucket-public-access-block' THEN 'bucket_public_access_block_incomplete' END AS rule,
		CASE WHEN (` + currentObjectBucket + `) AND (` + ownershipSource + `)<>'pending' THEN
			CASE WHEN schedule.kind='object-bucket-encryption' AND e.observed_at >= transaction_timestamp()-make_interval(secs=>$3) THEN e.state
				 WHEN schedule.kind='object-bucket-versioning' AND v.observed_at >= transaction_timestamp()-make_interval(secs=>$3) THEN v.state
				 WHEN schedule.kind='object-bucket-acl' AND l.observed_at >= transaction_timestamp()-make_interval(secs=>$3) THEN l.state
				 WHEN schedule.kind='object-bucket-public-access-block' AND b.observed_at >= transaction_timestamp()-make_interval(secs=>$3) THEN b.state
				 WHEN schedule.kind='object-bucket-replication' AND r.observed_at >= transaction_timestamp()-make_interval(secs=>$3)
				     THEN CASE WHEN r.state='active' THEN 'aligned' ELSE 'finding' END
				 WHEN schedule.kind='object-bucket-lifecycle' AND y.observed_at >= transaction_timestamp()-make_interval(secs=>$3)
				     AND jsonb_typeof(y.state->'current_expiration_rules')='number'
				     AND jsonb_typeof(y.state->'previous_expiration_rules')='number'
				     THEN CASE WHEN ` + bucketLifecycleExpirationConfigured + ` THEN 'finding' ELSE 'aligned' END
				 WHEN schedule.kind='object-bucket-retention' AND t.observed_at >= transaction_timestamp()-make_interval(secs=>$3)
				     THEN CASE WHEN t.state->>'state' IN ('unconfigured','bucket_in_progress') THEN 'finding' ELSE 'aligned' END
			END
		END AS state
	FROM cmp_inventory_scopes AS s
	JOIN cmp_inventory_objects AS o USING (scope_id)
	JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
	JOIN cmp_inventory_schedules AS schedule ON (schedule.tenant_id,schedule.account_id,schedule.region)=(s.tenant_id,s.account_id,'global')
		AND schedule.target_id='' AND schedule.enabled AND (schedule.kind IN ('object-bucket-encryption','object-bucket-versioning','object-bucket-acl')
			OR (schedule.alert_on_finding AND schedule.kind IN ('object-bucket-replication','object-bucket-lifecycle','object-bucket-retention'))
			OR (schedule.kind='object-bucket-public-access-block' AND a.provider IN ('alibaba-ecs','huawei-ecs')))` +
	bucketProtectionSnapshotJoins + bucketPublicAccessBlockSnapshotJoin + bucketDataProtectionSnapshotJoins + directInventoryOwnershipJoins + `
	WHERE s.tenant_id=$1 AND s.kind='object-bucket' AND s.region='global' AND o.removed_at IS NULL
		AND a.provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs') AND (` + projectedOwner + `)=$2
)`

func EvaluateBucketProtectionAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, bucketProtectionAlertBase+migrations.BucketProtectionAlerts(), tenant, project, DefaultBucketProtectionWindow)
	return err
}
