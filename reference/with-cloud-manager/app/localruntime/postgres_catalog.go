package localruntime

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const PostgresCatalogMigration = "0466_local_postgres_catalog_reads"
const postgresCatalogPageSize = 50
const PostgresAccessCatalogMigration = "0467_local_postgres_access_catalog"
const PostgresAccessDetailsMigration = "0468_local_postgres_access_details"

type postgresCatalogInput struct {
	postgresCatalogSelection
	Instance string `json:"instance"`
	Filter   string `json:"filter,omitempty"`
	Previous string `json:"previous,omitempty"`
}

type postgresCatalogPage struct {
	Databases   []PostgresDatabase         `json:"databases"`
	Roles       *[]postgresRole            `json:"roles,omitempty"`
	Grants      *[]postgresGrant           `json:"grants,omitempty"`
	Memberships *[]postgresMembership      `json:"memberships,omitempty"`
	Effective   *[]postgresEffectiveAccess `json:"effective,omitempty"`
	More        bool                       `json:"more"`
}

type postgresCatalogRead struct {
	ID        string               `json:"id"`
	Status    string               `json:"status"`
	ExpiresAt time.Time            `json:"expires_at"`
	Page      *postgresCatalogPage `json:"page,omitempty"`
}

type postgresCatalogWork struct {
	postgresCatalogSelection
	ID         string `json:"id"`
	Instance   string `json:"instance"`
	Generation string `json:"generation"`
	Filter     string `json:"filter"`
	After      string `json:"after"`
	Lease      string `json:"lease"`
}

type postgresCatalogClaim struct {
	Work *postgresCatalogWork `json:"work,omitempty"`
}

type postgresCatalogReceipt struct {
	Lease  string               `json:"lease"`
	Status string               `json:"status"`
	Page   *postgresCatalogPage `json:"page,omitempty"`
}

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
`, postgresCatalogPageSize+1)

func (input postgresCatalogInput) valid() bool {
	return input.postgresCatalogSelection.valid() && protectionScheduleName.MatchString(input.Instance) && validPostgresCatalogText(input.Filter) &&
		(input.Previous == "" || validConnectorPreflightLease(input.Previous))
}

func validPostgresCatalogText(text string) bool {
	return len(text) <= 256 && utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}

func (page postgresCatalogPage) valid(after string) bool {
	return page.Roles == nil && page.Grants == nil && page.Memberships == nil && page.Effective == nil && page.Databases != nil && len(page.Databases) <= postgresCatalogPageSize &&
		(!page.More || len(page.Databases) == postgresCatalogPageSize) && validPostgresDatabaseRows(page.Databases, after)
}

func queryPostgresCatalog(ctx context.Context, source postgresInventorySource, filter, after string) (*postgresCatalogPage, error) {
	raw, err := runPostgresInventoryQuery(ctx, source, postgresCatalogStatement, "needle="+filter, "cursor="+after)
	if err != nil {
		return nil, err
	}
	var observed struct {
		SystemID  string             `json:"system_identifier"`
		Databases []PostgresDatabase `json:"databases"`
	}
	if err := decodePostgresInventoryQuery(raw, &observed); err != nil || observed.SystemID != source.SystemID ||
		observed.Databases == nil || len(observed.Databases) > postgresCatalogPageSize+1 ||
		!validPostgresDatabaseRows(observed.Databases, after) {
		return nil, errObservation
	}
	hasNext := len(observed.Databases) > postgresCatalogPageSize
	return &postgresCatalogPage{Databases: observed.Databases[:min(len(observed.Databases), postgresCatalogPageSize)], More: hasNext}, nil
}
