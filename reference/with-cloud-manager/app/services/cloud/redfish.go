package cloud

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

type RedfishProfile struct {
	Ref                string `json:"credential_ref"`
	CredentialRevision int64  `json:"credential_revision"`
	redfish.Config
}

func (p RedfishProfile) matches(binding identity.CloudAccountBinding, verify bool) bool {
	revision := binding.Revision
	remoteMatches := p.Identity() == binding.RemoteIdentity
	switch binding.Mode {
	case "pending":
		if !verify {
			return false
		}
		revision++
		remoteMatches = remoteMatches || binding.RemoteIdentity == ""
	case "read_only", "write_enabled":
	default:
		return false
	}
	return binding.Provider == provider.Redfish && p.Ref != "" && binding.CredentialRef == p.Ref && remoteMatches &&
		p.CredentialRevision > 0 && p.CredentialRevision == revision
}

func RunRedfish(ctx context.Context, db *sql.DB, args []string, path string, transport http.RoundTripper) (result error) {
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
			result = errors.Join(result, client.Close(ctx))
		}
	}()
	return runInventoryCommand(ctx, db, args, provider.Redfish, profile.Ref, func(connectCtx context.Context, connection inventoryConnection) (inventoryReader, error) {
		verify := len(args) == 3
		if !profile.matches(connection.binding, verify) {
			return nil, &provider.Failure{Kind: provider.Unauthorized}
		}
		next, err := redfish.ConnectWithReadBudget(connectCtx, profile.Config, transport, connection.beforeRead(profile.Site, profile.Identity()))
		if err != nil {
			return nil, err
		}
		client = next
		if verify {
			scope := provider.Scope{Provider: provider.Redfish, RemoteIdentity: client.Identity(), Region: profile.Site, Kind: provider.BareMetal}
			if _, err := client.Discover(connectCtx, scope, ""); err != nil {
				return nil, err
			}
		}
		return client, nil
	})
}

func scanScheduledRedfish(ctx context.Context, db *sql.DB, task controller.Task, path string, transport http.RoundTripper) (result error) {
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
	binding, err := scheduledCloudBinding(ctx, db, task, profile.Ref)
	if err != nil {
		return err
	}
	if !profile.matches(binding, false) {
		return &provider.Failure{Kind: provider.Unauthorized}
	}
	budget := &scheduledReadBudget{store: controller.NewStore(db), task: task}
	client, err := redfish.ConnectWithReadBudget(ctx, profile.Config, transport, budget.checkSession)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, client.Close(ctx)) }()
	return scanScheduledInventory(ctx, inventory.NewStore(db), task, scheduledDiscovery{Discovery: client, budget: budget})
}
