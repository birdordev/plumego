package operations

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider"
)

type WorkloadScalePreview struct {
	Binding identity.CloudAccountBinding
	Change  provider.WorkloadScaleChange
	actor   string
	target  inventory.MutationTarget
}

func (s Store) ReadWorkloadScalePreview(ctx context.Context, token string, project identity.Scope, revision int64, input WorkloadScaleInput) (WorkloadScalePreview, error) {
	if revision < 1 || !operationKey.MatchString(input.Account) || !operationKey.MatchString(input.Region) ||
		!operationKey.MatchString(input.AssetID) || !input.Valid() || input.Snapshot == "" ||
		input.Replicas < 1 || input.Replicas > provider.MaxWorkloadScaleReplicas {
		return WorkloadScalePreview{}, ErrInvalid
	}
	var preview WorkloadScalePreview
	err := pgstandby.WithPrimaryRead(ctx, s.db, func(tx *sql.Tx) error {
		actor, err := operationActor(ctx, tx, token, project, identity.Manage)
		if err != nil {
			return err
		}
		target, item, err := inventory.PreviewWorkloadScaleTarget(ctx, tx, actor, input.Account, input.Region,
			input.AssetID, input.Snapshot, input.WorkloadScaleTarget)
		if err != nil {
			return err
		}
		if target.OwnershipRevision != revision {
			return identity.ErrAccountStale
		}
		if !publicCloudProvider(target.Provider) || (item.Desired == nil) {
			return ErrInvalid
		}
		change := provider.WorkloadScaleChange{WorkloadScaleTarget: input.WorkloadScaleTarget, Current: *item.Desired, Desired: input.Replicas}
		if !change.Valid() {
			return ErrInvalid
		}
		binding, err := identity.NewStore(tx).CloudAccountBinding(ctx, actor.Tenant, input.Account)
		if err != nil {
			return err
		}
		preview = WorkloadScalePreview{Binding: binding, Change: change, actor: actor.Principal, target: target}
		return nil
	})
	if err != nil {
		return WorkloadScalePreview{}, err
	}
	return preview, nil
}
