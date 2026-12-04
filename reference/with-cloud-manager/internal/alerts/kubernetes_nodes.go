package alerts

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/dbschema"
)

const KubernetesNodeAlertsMigration = "0337_kubernetes_site_node_alerts"
const KubernetesNodeConditionsMigration = "0339_kubernetes_site_node_conditions"
const KubernetesNodeNotReadyRule = "kubernetes_node_not_ready"
const KubernetesNodeConditionRule = "kubernetes_node_condition"
const KubernetesRolloutAlertsMigration = "0348_kubernetes_rollout_alerts"
const KubernetesRolloutDeadlineRule = "kubernetes_deployment_rollout_deadline"

func MigrateKubernetesNodeAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, KubernetesNodeAlertsMigration)
}

func MigrateKubernetesNodeConditions(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, KubernetesNodeConditionsMigration)
}

func MigrateKubernetesRolloutAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, KubernetesRolloutAlertsMigration)
}
