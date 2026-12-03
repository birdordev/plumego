package inventory

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/sitebudget"
)

type BareMetalEvidenceTarget struct {
	Asset                 MutationTarget
	Binding               identity.CloudAccountBinding
	actor                 identity.Scope
	account, site, system string
}

func (s Store) ReadBareMetalEvidenceTarget(ctx context.Context, project identity.Scope, token, account, site, system string) (BareMetalEvidenceTarget, error) {
	var target BareMetalEvidenceTarget
	err := pgstandby.WithPrimaryRead(ctx, s.db, func(tx *sql.Tx) error {
		var err error
		target, err = readBareMetalEvidenceTarget(ctx, tx, project, token, account, site, system)
		return err
	})
	if err != nil {
		return BareMetalEvidenceTarget{}, err
	}
	return target, nil
}

func readBareMetalEvidenceTarget(ctx context.Context, tx *sql.Tx, project identity.Scope, token, account, site, system string) (BareMetalEvidenceTarget, error) {
	auth := identity.NewStore(tx)
	actor, err := auth.AuthenticateRequest(ctx, token)
	if err != nil {
		return BareMetalEvidenceTarget{}, err
	}
	if actor.Tenant != project.Tenant {
		return BareMetalEvidenceTarget{}, identity.ErrForbidden
	}
	actor.Project = project.Project
	membership, err := auth.AuthorizeProject(ctx, actor, identity.Manage)
	if err != nil {
		return BareMetalEvidenceTarget{}, err
	}
	asset, err := ReadBareMetalTarget(ctx, tx, actor, account, site, system)
	if err != nil {
		return BareMetalEvidenceTarget{}, err
	}
	if asset.MembershipRevision != membership.Revision || asset.Provider != provider.Redfish || asset.RemoteIdentity == "" {
		return BareMetalEvidenceTarget{}, identity.ErrAccountStale
	}
	binding, err := auth.CloudAccountBinding(ctx, actor.Tenant, account)
	if err != nil {
		return BareMetalEvidenceTarget{}, err
	}
	if binding.Revision != asset.CredentialRevision || binding.Provider != asset.Provider || binding.RemoteIdentity != asset.RemoteIdentity {
		return BareMetalEvidenceTarget{}, identity.ErrAccountStale
	}
	return BareMetalEvidenceTarget{Asset: asset, Binding: binding, actor: actor, account: account, site: site, system: system}, nil
}

// BareMetalEvidenceReadGuard 为一次采证请求复核原始授权并接入共享额度。
func (s Store) BareMetalEvidenceReadGuard(target BareMetalEvidenceTarget, token string) func(context.Context, bool) error {
	scope := sitebudget.Scope{Provider: provider.Redfish, Tenant: target.actor.Tenant, Account: target.account, Region: target.site,
		RemoteIdentity: target.Binding.RemoteIdentity}
	return sitebudget.ReadGuard(s.db, scope, func(ctx context.Context, tx *sql.Tx) error {
		current, err := readBareMetalEvidenceTarget(ctx, tx, target.actor, token, target.account, target.site, target.system)
		if err != nil {
			return err
		}
		if current != target {
			return identity.ErrAccountStale
		}
		return nil
	})
}
