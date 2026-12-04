package alerts

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/dbschema"
)

const KubernetesNodeAlertsMigration = "0337_kubernetes_site_node_alerts"
const KubernetesNodeNotReadyRule = "kubernetes_node_not_ready"

func MigrateKubernetesNodeAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, KubernetesNodeAlertsMigration)
}
