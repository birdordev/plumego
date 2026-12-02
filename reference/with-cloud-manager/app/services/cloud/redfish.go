package cloud

import (
	"context"
	"database/sql"
	"net/http"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

type RedfishProfile struct {
	Ref string `json:"credential_ref"`
	redfish.Config
}

func RunRedfish(ctx context.Context, db *sql.DB, args []string, path string, transport http.RoundTripper) error {
	var profile RedfishProfile
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return err
	}
	if len(args) == 5 {
		region := args[3]
		if region == "-" {
			region = ""
		}
		if !redfish.SupportsInventory(region, provider.Kind(args[4])) {
			return inventory.ErrInvalidQuery
		}
		if region != "" && region != profile.Site {
			return &provider.Failure{Kind: provider.Unauthorized}
		}
	}
	var client *redfish.Client
	defer func() {
		if client != nil {
			client.Close()
		}
	}()
	return runInventoryCommand(ctx, db, args, provider.Redfish, profile.Ref, func(connectCtx context.Context) (inventoryReader, error) {
		next, err := redfish.Connect(connectCtx, profile.Config, transport)
		if err != nil {
			return nil, err
		}
		client = next
		if len(args) == 3 {
			binding, err := identity.NewStore(db).CloudAccountBinding(connectCtx, args[1], args[2])
			if err != nil || binding.Provider != provider.Redfish || binding.CredentialRef != profile.Ref ||
				(binding.RemoteIdentity != "" && binding.RemoteIdentity != client.Identity()) {
				return nil, &provider.Failure{Kind: provider.Unauthorized}
			}
			scope := provider.Scope{Provider: provider.Redfish, RemoteIdentity: client.Identity(), Region: profile.Site, Kind: provider.BareMetal}
			if _, err := client.Discover(connectCtx, scope, ""); err != nil {
				return nil, err
			}
		}
		return client, nil
	})
}

func scanScheduledRedfish(ctx context.Context, db *sql.DB, task controller.Task, path string, transport http.RoundTripper) error {
	if !redfish.SupportsInventory(task.Key.Region, task.Key.Kind) {
		return inventory.ErrInvalidQuery
	}
	var profile RedfishProfile
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return err
	}
	if task.Key.Region != "" && task.Key.Region != profile.Site {
		return &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := verifyScheduledProfile(ctx, db, task, profile.Ref, profile.Identity()); err != nil {
		return err
	}
	budget := &scheduledReadBudget{store: controller.NewStore(db), task: task}
	client, err := redfish.ConnectWithReadBudget(ctx, profile.Config, transport, budget.checkSession)
	if err != nil {
		return err
	}
	defer client.Close()
	return scanScheduledInventory(ctx, inventory.NewStore(db), task, scheduledDiscovery{Discovery: client, budget: budget})
}
