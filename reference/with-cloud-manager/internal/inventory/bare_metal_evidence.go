package inventory

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider"
)

type BareMetalEvidenceTarget struct {
	Asset   MutationTarget
	Binding identity.CloudAccountBinding
	actor   identity.Scope
}

func (s Store) ReadBareMetalEvidenceTarget(ctx context.Context, project identity.Scope, token, account, site, system string) (BareMetalEvidenceTarget, error) {
	var target BareMetalEvidenceTarget
	err := pgstandby.WithPrimaryRead(ctx, s.db, func(tx *sql.Tx) error {
		auth := identity.NewStore(tx)
		actor, err := auth.AuthenticateRequest(ctx, token)
		if err != nil {
			return err
		}
		if actor.Tenant != project.Tenant {
			return identity.ErrForbidden
		}
		actor.Project = project.Project
		membership, err := auth.AuthorizeProject(ctx, actor, identity.Manage)
		if err != nil {
			return err
		}
		asset, err := ReadBareMetalTarget(ctx, tx, actor, account, site, system)
		if err != nil {
			return err
		}
		if asset.MembershipRevision != membership.Revision || asset.Provider != provider.Redfish || asset.RemoteIdentity == "" {
			return identity.ErrAccountStale
		}
		binding, err := auth.CloudAccountBinding(ctx, actor.Tenant, account)
		if err != nil {
			return err
		}
		if binding.Revision != asset.CredentialRevision || binding.Provider != asset.Provider || binding.RemoteIdentity != asset.RemoteIdentity {
			return identity.ErrAccountStale
		}
		target = BareMetalEvidenceTarget{Asset: asset, Binding: binding, actor: actor}
		return nil
	})
	if err != nil {
		return BareMetalEvidenceTarget{}, err
	}
	return target, nil
}
