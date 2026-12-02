package cloud

import (
	"context"
	"database/sql"
	"net/http"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/awsec2"
	"with-cloud-manager/internal/provider/openstack"
)

func scanScheduledHybridCloud(ctx context.Context, db *sql.DB, task controller.Task, path string, transport http.RoundTripper) error {
	budget := &scheduledReadBudget{store: controller.NewStore(db), task: task}
	var client inventoryReader
	var expected string
	var err error
	switch task.Provider {
	case awsec2.Name:
		var profile AWSProfile
		if err := LoadPrivateProfile(path, &profile); err != nil {
			return err
		}
		expected, err = profile.RemoteIdentity()
		if err != nil {
			return err
		}
		if err := verifyHybridProfile(ctx, db, task, profile.Ref, expected); err != nil {
			return err
		}
		client, err = awsec2.ConnectWithReadBudget(ctx, profile.Config, transport, budget.checkAWS)
	case openstack.Name:
		var profile OpenStackProfile
		if err := LoadPrivateProfile(path, &profile); err != nil {
			return err
		}
		expected = profile.Site + ":" + profile.Project
		if err := verifyHybridProfile(ctx, db, task, profile.Ref, expected); err != nil {
			return err
		}
		client, err = openstack.ConnectWithReadBudget(ctx, profile.Config, &http.Client{Transport: transport}, budget.check)
	default:
		return &provider.Failure{Kind: provider.Unsupported}
	}
	if err != nil {
		return err
	}
	if client.Identity() != expected {
		return &provider.Failure{Kind: provider.Unauthorized}
	}
	return scanScheduledInventory(ctx, inventory.NewStore(db), task, scheduledDiscovery{Discovery: client, budget: budget})
}

func verifyHybridProfile(ctx context.Context, db *sql.DB, task controller.Task, ref, expected string) error {
	binding, err := scheduledCloudBinding(ctx, db, task, ref)
	if err != nil {
		return err
	}
	if binding.RemoteIdentity != expected {
		return &provider.Failure{Kind: provider.Unauthorized}
	}
	return nil
}
