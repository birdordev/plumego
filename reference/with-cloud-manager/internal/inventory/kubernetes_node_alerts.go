package inventory

import (
	"context"
	"database/sql"

	"with-cloud-manager/migrations"
)

const kubernetesNodeAlertEvidence = `WITH monitored AS MATERIALIZED (
	SELECT s.scope_id,o.external_id AS cluster_id,s.account_id,s.region,
		CASE WHEN (` + currentCluster + `) AND snapshot.credential_revision=a.credential_revision
			AND snapshot.refresh_started_at>=schedule.scheduled_at AND snapshot.observed_at>=snapshot.refresh_started_at
			AND snapshot.observed_at BETWEEN transaction_timestamp()-make_interval(secs=>GREATEST(3*schedule.interval_seconds,$3))
				AND transaction_timestamp() THEN snapshot.nodes END AS nodes
	FROM cmp_inventory_schedules AS schedule
	JOIN cmp_inventory_scopes AS s ON (s.tenant_id,s.account_id,s.region)=(schedule.tenant_id,schedule.account_id,schedule.region)
		AND s.kind='kubernetes-cluster'
	JOIN cmp_cloud_accounts AS a ON (a.tenant_id,a.account_id)=(s.tenant_id,s.account_id)
	JOIN cmp_inventory_objects AS o ON (o.scope_id,o.external_id)=(s.scope_id,schedule.target_id)
	LEFT JOIN cmp_cluster_nodes AS snapshot ON (snapshot.scope_id,snapshot.external_id)=(o.scope_id,o.external_id)` +
	directInventoryOwnershipJoins + `
	WHERE s.tenant_id=$1 AND a.project_id=$2 AND a.provider='kubernetes-site' AND a.mode NOT IN ('suspended','revoked')
		AND schedule.kind='kubernetes-nodes' AND schedule.enabled AND o.removed_at IS NULL AND (` + directAssetVisibility + `)
)`

func EvaluateKubernetesNodeAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, kubernetesNodeAlertEvidence+migrations.KubernetesNodeAlerts(), tenant, project, DefaultFreshnessWindow)
	return err
}
