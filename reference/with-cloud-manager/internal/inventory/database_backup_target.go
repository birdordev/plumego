package inventory

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func DatabaseBackupMutationTarget(ctx context.Context, tx *sql.Tx, target MutationTarget, id string) (provider.DatabaseDetails, error) {
	var details provider.DatabaseDetails
	err := tx.QueryRowContext(ctx, `SELECT o.database_instance->>'product',o.database_instance->>'engine'
		FROM cmp_inventory_objects AS o JOIN cmp_inventory_scopes AS s USING(scope_id)
		WHERE (o.scope_id,o.external_id)=($1,$2) AND s.credential_revision=$3
		  AND o.database_instance->>'product' IS NOT NULL AND o.database_instance->>'engine' IS NOT NULL`,
		target.ScopeID, id, target.CredentialRevision).Scan(&details.Product, &details.Engine)
	if errors.Is(err, sql.ErrNoRows) {
		err = identity.ErrAccountStale
	}
	return details, err
}
