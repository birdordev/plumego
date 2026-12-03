package cloud

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"time"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/vsphere"
)

type VSphereProfile struct {
	Ref string `json:"credential_ref"`
	vsphere.Config
}

func RunVSphere(ctx context.Context, db *sql.DB, args []string, path string, transport http.RoundTripper) (err error) {
	var region string
	if len(args) == 5 {
		region = args[3]
		if region == "-" {
			region = ""
		}
		if !vsphere.SupportsInventory(region, provider.Kind(args[4])) {
			return inventory.ErrInvalidQuery
		}
	}
	var profile VSphereProfile
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return err
	}
	if region != "" && !slices.Contains(profile.Datacenters, region) {
		return &provider.Failure{Kind: provider.Unauthorized}
	}
	var client *vsphere.Client
	defer func() {
		err = errors.Join(err, closeVSphere(ctx, client))
	}()
	return runInventoryCommand(ctx, db, args, provider.VSphere, profile.Ref, func(connectCtx context.Context, connection inventoryConnection) (inventoryReader, error) {
		connect, err := vsphere.ConnectWithReadBudget(connectCtx, profile.Config, transport, connection.beforeRead("", profile.Identity()))
		if err != nil {
			return nil, err
		}
		client = connect
		return client, nil
	})
}

func scanScheduledVSphere(ctx context.Context, db *sql.DB, task controller.Task, path string, transport http.RoundTripper) (err error) {
	if !vsphere.SupportsInventory(task.Key.Region, task.Key.Kind) {
		return inventory.ErrInvalidQuery
	}
	var profile VSphereProfile
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return err
	}
	if task.Key.Region != "" && !slices.Contains(profile.Datacenters, task.Key.Region) {
		return &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := verifyScheduledProfile(ctx, db, task, profile.Ref, profile.Identity()); err != nil {
		return err
	}
	budget := &scheduledReadBudget{store: controller.NewStore(db), task: task}
	client, err := vsphere.ConnectWithReadBudget(ctx, profile.Config, transport, budget.checkSession)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeVSphere(ctx, client)) }()
	return scanScheduledInventory(ctx, inventory.NewStore(db), task, scheduledDiscovery{Discovery: client, budget: budget})
}

func closeVSphere(ctx context.Context, client *vsphere.Client) error {
	if client == nil {
		return nil
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	return client.Close(cleanup)
}
