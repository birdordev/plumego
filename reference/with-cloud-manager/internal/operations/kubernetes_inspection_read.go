package operations

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/sitebudget"
)

type inspectionTargetLoader[T any] func(context.Context, *sql.Tx, *T) error

func readInspectionTarget[T any](ctx context.Context, db *sql.DB, load inspectionTargetLoader[T]) (T, error) {
	var target T
	err := pgstandby.WithPrimaryRead(ctx, db, func(tx *sql.Tx) error {
		return load(ctx, tx, &target)
	})
	if err != nil {
		var empty T
		return empty, err
	}
	return target, nil
}

func kubernetesInspectionReadGuard[T any](db *sql.DB, tenant, account, region string, binding identity.CloudAccountBinding,
	load inspectionTargetLoader[T], matches func(T) bool,
) func(context.Context, bool) error {
	if binding.Provider != provider.KubernetesSite {
		return nil
	}
	scope := sitebudget.Scope{Provider: binding.Provider, Tenant: tenant, Account: account, Region: region, RemoteIdentity: binding.RemoteIdentity}
	return sitebudget.ReadGuard(db, scope, func(ctx context.Context, tx *sql.Tx) error {
		var current T
		if err := load(ctx, tx, &current); err != nil {
			return err
		}
		if !matches(current) {
			return identity.ErrAccountStale
		}
		return nil
	})
}
