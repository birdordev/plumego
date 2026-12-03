package inventory

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/sitebudget"
)

// ManualInventoryReadGuard 将人工读取绑定到账号代次和已有的扫描租约。
func (s Store) ManualInventoryReadGuard(key Key, binding identity.CloudAccountBinding, claim Claim,
	region, expectedRemote string,
) func(context.Context, bool) error {
	remote := binding.RemoteIdentity
	if remote == "" {
		remote = expectedRemote
	} else if expectedRemote != "" && remote != expectedRemote {
		return func(context.Context, bool) error {
			return &provider.Failure{Kind: provider.Unauthorized}
		}
	}
	if key.Region != "" {
		region = key.Region
	}
	scope := sitebudget.Scope{Provider: binding.Provider, Tenant: key.Tenant, Account: key.Account, Region: region, RemoteIdentity: remote}
	return sitebudget.ReadGuard(s.db, scope, func(ctx context.Context, tx *sql.Tx) error {
		current, err := identity.NewStore(tx).CloudAccountBinding(ctx, key.Tenant, key.Account)
		if errors.Is(err, identity.ErrForbidden) {
			return ErrStale
		}
		if err != nil {
			return err
		}
		if binding != current {
			return ErrStale
		}
		if claim.id == 0 {
			return nil
		}
		var activeClaim bool
		err = tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1"+currentScope+" AND s.running)",
			claim.id, claim.fence, claim.generation).Scan(&activeClaim)
		if err == nil && !activeClaim {
			return ErrStale
		}
		return err
	})
}
