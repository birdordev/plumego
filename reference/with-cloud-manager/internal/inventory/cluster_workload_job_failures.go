package inventory

import (
	"context"
	"database/sql"
	"encoding/json"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/provider"
)

const KubernetesJobFailureObservationsMigration = "0350_kubernetes_job_failure_observations"

func MigrateKubernetesJobFailureObservations(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, KubernetesJobFailureObservationsMigration)
}

func encodeDisappearedJobFailures(scope provider.Scope, records []provider.JobFailureObservation) (string, error) {
	if scope.Provider != provider.KubernetesSite || len(records) == 0 {
		return "", nil
	}
	// 32 个命名空间各保留至多 2 轮的 256 个事件，加上上次快照中的 5,000 个对象。
	const maxRecords = 32*2*256 + provider.MaxClusterWorkloads
	if len(records) > maxRecords {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	for _, record := range records {
		if !record.Valid() {
			return "", &provider.Failure{Kind: provider.InvalidResponse}
		}
	}
	payload, err := json.Marshal(records)
	if err != nil {
		return "", err
	}
	return string(payload), nil
}

const insertDisappearedJobFailures = `INSERT INTO cmp_kubernetes_job_failure_observations
	(scope_id,external_id,schedule_id,enabled_at,project_id,credential_revision,job_uid,finished_at,expires_at,failure_code)
	SELECT $1,$2,schedule.schedule_id,schedule.scheduled_at,account.project_id,$3,failure.job_uid,failure.finished_at,
		failure.finished_at+make_interval(secs=>GREATEST(3*schedule.interval_seconds,$7)),failure.failure_code
	FROM cmp_inventory_scopes AS scope
	JOIN cmp_cloud_accounts AS account USING (tenant_id,account_id)
	JOIN cmp_inventory_schedules AS schedule USING (tenant_id,account_id,region)
	CROSS JOIN LATERAL jsonb_to_recordset($5::jsonb) AS failure(job_uid text,finished_at timestamptz,failure_code text)
	WHERE scope.scope_id=$1 AND account.project_id=$6 AND account.credential_revision=$3
		AND schedule.kind='kubernetes-workload-watch' AND schedule.target_id=$2 AND schedule.enabled
		AND schedule.scheduled_at<=$4 AND schedule.last_outcome='success'
		AND schedule.last_verified_success_revision=$3 AND schedule.last_verified_success_at=schedule.last_finished_at
		AND schedule.last_finished_at>=$4
		AND failure.finished_at BETWEEN GREATEST(date_trunc('second',schedule.scheduled_at),
			schedule.last_finished_at-make_interval(secs=>GREATEST(3*schedule.interval_seconds,$7))) AND schedule.last_finished_at
	ON CONFLICT DO NOTHING`
