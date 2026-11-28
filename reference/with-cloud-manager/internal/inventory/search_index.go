package inventory

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/dbschema"
)

const InstanceSearchTermsMigration = "0200_inventory_instance_search_terms"
const InstanceSearchIndexMigration = "0201_inventory_instance_search_index"

var ErrInstanceSearchIndexConflict = errors.New("inventory instance search index definition conflicts with migration")

func MigrateInstanceSearchIndex(ctx context.Context, db *sql.DB) error {
	return dbschema.ApplyOnline(ctx, db, InstanceSearchIndexMigration, func(ctx context.Context, conn *sql.Conn) error {
		index := dbschema.OnlineIndex{Name: "cmp_inventory_live_instance_search", Table: "cmp_inventory_objects",
			Conflict:   ErrInstanceSearchIndexConflict,
			Definition: " USING gin (cmp_inventory_instance_search_terms(name, external_id, public_addresses, instance_type)) WHERE (removed_at IS NULL)"}
		return index.Ensure(ctx, conn)
	})
}
