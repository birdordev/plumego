package operations

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/pgstandby"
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
	var access NodeDrainPreviewAccess
	err := pgstandby.WithPrimaryRead(ctx, s.db, func(tx *sql.Tx) error {
		actor, err := operationActor(ctx, tx, token, project, identity.Manage)
		if err != nil {
			return err
		}
		target, err := inventory.PreviewNodeDrainTarget(ctx, tx, actor, input.Account, input.Region, input.AssetID, input.Snapshot, input.NodeDrainTarget)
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
		access = NodeDrainPreviewAccess{Binding: binding, actor: actor.Principal, target: target}
		return nil
	})
	return access, err
}
