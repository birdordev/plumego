package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"with-cloud-manager/internal/dbschema"
)

const HumanIdentityIndexesMigration = "0188_human_identity_indexes"

var ErrHumanIdentityIndexConflict = errors.New("human identity index definition conflicts with migration")

func MigrateHumanIdentityIndexes(ctx context.Context, db *sql.DB) error {
	return dbschema.ApplyOnline(ctx, db, HumanIdentityIndexesMigration, func(ctx context.Context, conn *sql.Conn) error {
		for _, index := range []dbschema.OnlineIndex{
			{Name: "cmp_browser_sessions_principal", Table: "cmp_browser_sessions", Conflict: ErrHumanIdentityIndexConflict,
				Definition: " USING btree (tenant_id, principal_id)"},
			{Name: "cmp_memberships_principal", Table: "cmp_memberships", Conflict: ErrHumanIdentityIndexConflict,
				Definition: " USING btree (tenant_id, principal_id, project_id)"},
			{Name: "cmp_service_tokens_principal_live", Table: "cmp_service_tokens", Conflict: ErrHumanIdentityIndexConflict,
				Definition: " USING btree (tenant_id, principal_id, expires_at) WHERE (revoked_at IS NULL)"},
		} {
			if err := index.Ensure(ctx, conn); err != nil {
				return fmt.Errorf("index %s: %w", index.Name, err)
			}
		}
		return nil
	})
}
