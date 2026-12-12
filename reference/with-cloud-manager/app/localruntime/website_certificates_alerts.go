package localruntime

import (
	"context"
	"database/sql"

	"with-cloud-manager/migrations"
)

func EvaluateWebsiteCertificateAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	if _, err := tx.ExecContext(ctx, migrations.LocalWebsiteCertificateAlerts(), tenant, project); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM cmp_local_website_certificates
		WHERE (tenant_id,project_id)=($1,$2) AND last_attempt<statement_timestamp()-interval '7 days'`, tenant, project)
	return err
}
