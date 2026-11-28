package inventory

import (
	"context"
	"database/sql"

	"with-cloud-manager/migrations"
)

const instancePowerAlertEvidence = instancePowerNative + `, tracked AS MATERIALIZED (
	SELECT d.scope_id::text||'/'||d.external_id AS subject_id,d.external_id AS asset_id,
		s.account_id,s.region,d.state AS desired,` + comparableObservedPower + ` AS observed` + instancePowerJoins + `
	WHERE ` + trackedInstancePower + `
)`

func EvaluateInstancePowerAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, instancePowerAlertEvidence+migrations.InstancePowerDriftAlerts(), instancePowerArgs(tenant, project)...)
	return err
}
