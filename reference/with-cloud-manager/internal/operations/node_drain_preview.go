package operations

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type NodeDrainPreviewInput struct {
	Account           string `json:"account"`
	Region            string `json:"region"`
	AssetID           string `json:"asset_id"`
	Snapshot          string `json:"snapshot"`
	OwnershipRevision int64  `json:"ownership_revision"`
	provider.NodeDrainTarget
}

type NodeDrainPreviewAccess struct {
	Binding identity.CloudAccountBinding
	actor   string
	target  inventory.MutationTarget
}

func (s Store) ReadNodeDrainPreviewAccess(ctx context.Context, token string, project identity.Scope, input NodeDrainPreviewInput) (NodeDrainPreviewAccess, error) {
	if input.OwnershipRevision < 1 || !operationKey.MatchString(input.Account) || !operationKey.MatchString(input.Region) ||
		!operationKey.MatchString(input.AssetID) || input.Snapshot == "" || !input.Valid() {
		return NodeDrainPreviewAccess{}, ErrInvalid
	}
	return readInspectionTarget(ctx, s.db, func(ctx context.Context, tx *sql.Tx, access *NodeDrainPreviewAccess) error {
		return readNodeDrainPreviewAccess(ctx, tx, token, project, input, access)
	})
}

func (s Store) NodeDrainPreviewReadGuard(project identity.Scope, token string, input NodeDrainPreviewInput, target NodeDrainPreviewAccess) func(context.Context, bool) error {
	return kubernetesInspectionReadGuard(s.db, project.Tenant, input.Account, input.Region, target.Binding,
		func(ctx context.Context, tx *sql.Tx, current *NodeDrainPreviewAccess) error {
			return readNodeDrainPreviewAccess(ctx, tx, token, project, input, current)
		}, func(current NodeDrainPreviewAccess) bool { return current == target })
}

func readNodeDrainPreviewAccess(ctx context.Context, tx *sql.Tx, token string, project identity.Scope, input NodeDrainPreviewInput, access *NodeDrainPreviewAccess) error {
	actor, err := operationActor(ctx, tx, token, project, identity.Manage)
	if err != nil {
		return err
	}
	target, err := inventory.PreviewSiteNodeTarget(ctx, tx, actor, input.Account, input.Region, input.AssetID, input.Snapshot, input.NodeDrainTarget)
	if err != nil {
		return err
	}
	if target.OwnershipRevision != input.OwnershipRevision {
		return identity.ErrAccountStale
	}
	binding, err := identity.NewStore(tx).CloudAccountBinding(ctx, actor.Tenant, input.Account)
	if err != nil {
		return err
	}
	*access = NodeDrainPreviewAccess{Binding: binding, actor: actor.Principal, target: target}
	return nil
}
