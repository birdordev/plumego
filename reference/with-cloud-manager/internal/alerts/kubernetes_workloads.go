package alerts

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/dbschema"
)

const KubernetesRolloutAlertsMigration = "0348_kubernetes_rollout_alerts"
const KubernetesJobAlertsMigration = "0349_kubernetes_job_alerts"
const KubernetesRolloutDeadlineRule = "kubernetes_deployment_rollout_deadline"
const KubernetesJobFailedRule = "kubernetes_job_failed"

func MigrateKubernetesRolloutAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, KubernetesRolloutAlertsMigration)
}

func MigrateKubernetesJobAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, KubernetesJobAlertsMigration)
}
