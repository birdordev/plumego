package cloud

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func prepareScheduledSiteNetworkPolicies(ctx context.Context, db *sql.DB, task controller.Task, path string) (controller.Publish, error) {
	profile, err := loadScheduledKubernetesSite(ctx, db, task, path)
	if err != nil {
		return nil, err
	}
	if task.TargetID != profile.IdentityUID {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	config, err := loadIndependentSiteReader(profile, profile.snapshotReader(controller.NetworkPolicyScheduleKind).path)
	if err != nil {
		return nil, err
	}
	client, err := scheduledKubernetesSite(db, task, profile, config)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	return inventory.NewStore(db).PrepareClusterNetworkPolicies(ctx, task.Key, task.TargetID, task.CredentialRevision, client)
}
