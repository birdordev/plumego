package localruntime

import (
	"context"
	"fmt"
)

var postgresCatalogStatement = fmt.Sprintf(`
WITH sample AS (
    SELECT d.oid::bigint AS oid, d.datname::text AS name, pg_catalog.pg_get_userbyid(d.datdba) AS owner,
           d.datallowconn AS accepts_connections, d.datconnlimit AS connection_limit,
           pg_catalog.pg_stat_get_db_numbackends(d.oid) AS connections
    FROM pg_catalog.pg_database d
    WHERE NOT d.datistemplate AND d.datname::text COLLATE "C" > :'cursor' COLLATE "C"
      AND (strpos(lower(d.datname::text),lower(:'needle')) > 0
           OR strpos(lower(pg_catalog.pg_get_userbyid(d.datdba)::text),lower(:'needle')) > 0)
    ORDER BY d.datname::text COLLATE "C" LIMIT %d
)
SELECT pg_catalog.json_build_object(
    'system_identifier', ctl.system_identifier::text,
    'databases', COALESCE((SELECT pg_catalog.json_agg(sample ORDER BY name COLLATE "C") FROM sample), '[]'::json)
)
FROM pg_catalog.pg_control_system() ctl
`, databaseCatalogPageSize+1)

func (page databaseCatalogPage) valid(after string) bool {
	return page.Roles == nil && page.Grants == nil && page.Memberships == nil && page.Effective == nil && page.Databases != nil && len(page.Databases) <= databaseCatalogPageSize &&
		(!page.More || len(page.Databases) == databaseCatalogPageSize) && validPostgresDatabaseRows(page.Databases, after)
}

func queryPostgresCatalog(ctx context.Context, source postgresInventorySource, filter, after string) (*databaseCatalogPage, error) {
	raw, err := runPostgresInventoryQuery(ctx, source, postgresCatalogStatement, "needle="+filter, "cursor="+after)
	if err != nil {
		return nil, err
	}
	var observed struct {
		SystemID  string             `json:"system_identifier"`
		Databases []PostgresDatabase `json:"databases"`
	}
	if err := decodePostgresInventoryQuery(raw, &observed); err != nil || observed.SystemID != source.SystemID ||
		observed.Databases == nil || len(observed.Databases) > databaseCatalogPageSize+1 ||
		!validPostgresDatabaseRows(observed.Databases, after) {
		return nil, errObservation
	}
	hasNext := len(observed.Databases) > databaseCatalogPageSize
	return &databaseCatalogPage{Databases: observed.Databases[:min(len(observed.Databases), databaseCatalogPageSize)], More: hasNext}, nil
}
