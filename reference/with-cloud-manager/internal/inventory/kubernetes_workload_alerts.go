package inventory

import (
	"context"
	"database/sql"

	"with-cloud-manager/migrations"
)

const kubernetesWorkloadAlertEvidence = `WITH monitored AS MATERIALIZED (
	SELECT s.scope_id,o.external_id AS cluster_id,s.account_id,s.region,schedule.last_finished_at,
		schedule.schedule_id,schedule.scheduled_at,a.credential_revision,(` + currentCluster + `) AS current_cluster,
		GREATEST(date_trunc('second',schedule.scheduled_at),
			transaction_timestamp()-make_interval(secs=>GREATEST(3*schedule.interval_seconds,$3))) AS failure_from,
		CASE WHEN (` + currentCluster + `) AND snapshot.credential_revision=a.credential_revision
			AND snapshot.watch_snapshot_id=snapshot.snapshot_id
			AND snapshot.refresh_started_at>=schedule.scheduled_at
			AND schedule.last_outcome='success' AND schedule.last_verified_success_revision=a.credential_revision
			AND schedule.last_verified_success_at=schedule.last_finished_at AND schedule.last_finished_at>=snapshot.refresh_started_at
			AND snapshot.refresh_started_at BETWEEN transaction_timestamp()-make_interval(secs=>GREATEST(3*schedule.interval_seconds,$3))
				AND transaction_timestamp() AND schedule.last_finished_at<=transaction_timestamp()
			THEN snapshot.workloads END AS workloads
	FROM cmp_inventory_schedules AS schedule
	JOIN cmp_inventory_scopes AS s ON (s.tenant_id,s.account_id,s.region)=(schedule.tenant_id,schedule.account_id,schedule.region)
		AND s.kind='kubernetes-cluster'
	JOIN cmp_cloud_accounts AS a ON (a.tenant_id,a.account_id)=(s.tenant_id,s.account_id)
	JOIN cmp_inventory_objects AS o ON (o.scope_id,o.external_id)=(s.scope_id,schedule.target_id)
	LEFT JOIN cmp_cluster_workloads AS snapshot ON (snapshot.scope_id,snapshot.external_id)=(o.scope_id,o.external_id)` +
	directInventoryOwnershipJoins + `
	WHERE s.tenant_id=$1 AND a.project_id=$2 AND a.provider='kubernetes-site' AND a.mode NOT IN ('suspended','revoked')
		AND schedule.kind='kubernetes-workload-watch' AND schedule.enabled AND o.removed_at IS NULL AND (` + directAssetVisibility + `)
)`

func EvaluateKubernetesWorkloadAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	query := kubernetesWorkloadAlertEvidence + migrations.KubernetesJobFailureWitnesses()
	var endedJobs bool
	err := tx.QueryRowContext(ctx, query+migrations.KubernetesWorkloadAlerts(), tenant, project, DefaultFreshnessWindow).Scan(&endedJobs)
	if err != nil || !endedJobs {
		return err
	}
	_, err = tx.ExecContext(ctx, query+migrations.KubernetesJobFailureSettlement(), tenant, project, DefaultFreshnessWindow)
	return err
}
