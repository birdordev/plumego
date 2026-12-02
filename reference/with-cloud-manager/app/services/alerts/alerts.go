package alertservice

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/billing"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
)

func EvaluateProjectAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	if err := operations.ExpireProjectApprovals(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := billing.EvaluateProjectBudgetAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := inventory.EvaluateBucketProtectionAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := inventory.EvaluateDatabaseProtectionAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := inventory.EvaluateCacheProtectionAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := inventory.EvaluateTagPolicyAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := inventory.EvaluateInstancePowerAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	return alerts.EvaluateOperationQueueAlerts(ctx, tx, tenant, project)
}
