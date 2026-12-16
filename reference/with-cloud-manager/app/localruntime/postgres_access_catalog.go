package localruntime

import (
	"context"
	"fmt"
	"strconv"
)

const (
	postgresDatabasesView   = "databases"
	postgresRolesView       = "roles"
	postgresGrantsView      = "grants"
	postgresMembershipsView = "memberships"
	postgresEffectiveView   = "effective"
)

type databaseCatalogSelection struct {
	View         string `json:"view,omitempty"`
	DatabaseOID  uint32 `json:"database_oid,omitempty"`
	DatabaseName string `json:"database_name,omitempty"`
}

func (selection databaseCatalogSelection) kind() string {
	if selection.View == "" {
		return postgresDatabasesView
	}
	return selection.View
}

func (selection databaseCatalogSelection) valid() bool {
	switch selection.kind() {
	case postgresDatabasesView, postgresRolesView, postgresMembershipsView, mysqlDatabasesView:
		return selection.DatabaseOID == 0 && selection.DatabaseName == ""
	case mysqlGrantsView, mysqlRoleAccessView, mysqlObjectGrantsView:
		return selection.DatabaseOID == 0 && validManagedMySQLDatabase(selection.DatabaseName)
	case postgresGrantsView, postgresEffectiveView:
		return selection.DatabaseOID != 0 && selection.DatabaseName != "" && validDatabaseCatalogText(selection.DatabaseName)
	default:
		return false
	}
}

type postgresRole struct {
	OID             uint32 `json:"oid"`
	Name            string `json:"name"`
	Login           bool   `json:"login"`
	Superuser       bool   `json:"superuser"`
	CreateDatabase  bool   `json:"create_database"`
	CreateRole      bool   `json:"create_role"`
	Replication     bool   `json:"replication"`
	BypassRLS       bool   `json:"bypass_rls"`
	ConnectionLimit int    `json:"connection_limit"`
}

type postgresGrant struct {
	GranteeOID  uint32 `json:"grantee_oid"`
	Grantee     string `json:"grantee"`
	GrantorOID  uint32 `json:"grantor_oid"`
	Grantor     string `json:"grantor"`
	Privilege   string `json:"privilege"`
	GrantOption bool   `json:"grant_option"`
}

func (grant postgresGrant) cursor() string {
	return fmt.Sprintf("%010d/%010d/%s", grant.GranteeOID, grant.GrantorOID, grant.Privilege)
}

func (page databaseCatalogPage) matches(selection databaseCatalogSelection, after, filter string) bool {
	if selection.mysql() {
		if page.Databases != nil || page.Roles != nil || page.Grants != nil || page.Memberships != nil || page.Effective != nil {
			return false
		}
		if selection.kind() == mysqlObjectGrantsView {
			return page.MySQLDatabases == nil && page.MySQLGrants == nil && page.MySQLRoleAccess == nil &&
				page.MySQLObjectGrants != nil && page.MySQLObjectGrants.matches(selection.DatabaseName, filter, after, page.More)
		}
		if page.MySQLObjectGrants != nil {
			return false
		}
		if selection.kind() == mysqlRoleAccessView {
			return page.MySQLDatabases == nil && page.MySQLGrants == nil && page.MySQLRoleAccess != nil &&
				page.MySQLRoleAccess.matches(filter, after, page.More)
		}
		if page.MySQLRoleAccess != nil {
			return false
		}
		if selection.kind() == mysqlGrantsView {
			return page.MySQLDatabases == nil && page.MySQLGrants != nil && *page.MySQLGrants != nil &&
				validPostgresAccessCount(len(*page.MySQLGrants), page.More) && validMySQLGrantRows(*page.MySQLGrants, after)
		}
		return page.MySQLGrants == nil && page.MySQLDatabases != nil && *page.MySQLDatabases != nil &&
			validPostgresAccessCount(len(*page.MySQLDatabases), page.More) && validMySQLDatabaseRows(*page.MySQLDatabases, after)
	}
	if page.MySQLDatabases != nil || page.MySQLGrants != nil || page.MySQLRoleAccess != nil || page.MySQLObjectGrants != nil {
		return false
	}
	if page.Memberships != nil || page.Effective != nil {
		return page.matchesAccessDetails(selection, after)
	}
	switch selection.kind() {
	case postgresDatabasesView:
		return page.valid(after)
	case postgresRolesView:
		if page.Databases != nil || page.Grants != nil || page.Roles == nil ||
			!validPostgresAccessCount(len(*page.Roles), page.More) {
			return false
		}
		ids := make(map[uint32]struct{}, len(*page.Roles))
		for _, role := range *page.Roles {
			_, duplicate := ids[role.OID]
			if duplicate || role.OID == 0 || role.Name <= after || !validDatabaseCatalogText(role.Name) ||
				role.ConnectionLimit < -1 || role.ConnectionLimit > 2147483647 {
				return false
			}
			ids[role.OID] = struct{}{}
			after = role.Name
		}
		return true
	case postgresGrantsView:
		if page.Databases != nil || page.Roles != nil || page.Grants == nil ||
			!validPostgresAccessCount(len(*page.Grants), page.More) {
			return false
		}
		for _, grant := range *page.Grants {
			if grant.cursor() <= after || grant.GrantorOID == 0 || grant.Grantor == "" ||
				!validDatabaseCatalogText(grant.Grantor) || !validDatabaseCatalogText(grant.Grantee) ||
				(grant.GranteeOID == 0) != (grant.Grantee == "") {
				return false
			}
			switch grant.Privilege {
			case "CONNECT", "CREATE", "TEMPORARY":
			default:
				return false
			}
			after = grant.cursor()
		}
		return true
	default:
		return false
	}
}

func validPostgresAccessCount(count int, more bool) bool {
	return count <= databaseCatalogPageSize && (!more || count == databaseCatalogPageSize)
}

func (page databaseCatalogPage) continuation(selection databaseCatalogSelection) string {
	switch selection.kind() {
	case mysqlObjectGrantsView:
		rows := page.MySQLObjectGrants.Entries
		return rows[len(rows)-1].cursor()
	case mysqlRoleAccessView:
		rows := page.MySQLRoleAccess.Roles
		return rows[len(rows)-1].cursor()
	case mysqlGrantsView:
		rows := *page.MySQLGrants
		return rows[len(rows)-1].cursor()
	case mysqlDatabasesView:
		rows := *page.MySQLDatabases
		return rows[len(rows)-1].Name
	case postgresMembershipsView:
		rows := *page.Memberships
		return rows[len(rows)-1].cursor()
	case postgresEffectiveView:
		rows := *page.Effective
		return rows[len(rows)-1].Role
	case postgresRolesView:
		rows := *page.Roles
		return rows[len(rows)-1].Name
	case postgresGrantsView:
		rows := *page.Grants
		return rows[len(rows)-1].cursor()
	default:
		return page.Databases[len(page.Databases)-1].Name
	}
}

var postgresRolesStatement = fmt.Sprintf(`
WITH sample AS (
    SELECT oid::bigint AS oid, rolname::text AS name, rolcanlogin AS login, rolsuper AS superuser,
           rolcreatedb AS create_database, rolcreaterole AS create_role, rolreplication AS replication,
           rolbypassrls AS bypass_rls, rolconnlimit AS connection_limit
    FROM pg_catalog.pg_roles
    WHERE rolname::text COLLATE "C" > :'cursor' COLLATE "C" AND strpos(lower(rolname::text), lower(:'needle'))>0
    ORDER BY rolname::text COLLATE "C" LIMIT %d
)
SELECT pg_catalog.json_build_object(
    'system_identifier', ctl.system_identifier::text,
    'roles', COALESCE((SELECT pg_catalog.json_agg(sample ORDER BY name COLLATE "C") FROM sample), '[]'::json)
)
FROM pg_catalog.pg_control_system() ctl
`, databaseCatalogPageSize+1)

var postgresGrantsStatement = fmt.Sprintf(`
WITH target AS (
    SELECT datacl,datdba FROM pg_catalog.pg_database
    WHERE oid=:'database_oid'::oid AND datname::text=:'database_name' AND NOT datistemplate
), acl AS (
    SELECT a.grantee::bigint AS grantee_oid, a.grantor::bigint AS grantor_oid,
           CASE WHEN a.grantee=0 THEN '' ELSE pg_catalog.pg_get_userbyid(a.grantee)::text END AS grantee,
           pg_catalog.pg_get_userbyid(a.grantor)::text AS grantor,
           a.privilege_type AS privilege,a.is_grantable AS grant_option,
           lpad(a.grantee::text,10,'0')||'/'||lpad(a.grantor::text,10,'0')||'/'||a.privilege_type AS cursor
    FROM target t CROSS JOIN LATERAL pg_catalog.aclexplode(COALESCE(t.datacl,pg_catalog.acldefault('d',t.datdba))) a
), sample AS (
    SELECT grantee_oid,grantor_oid,grantee,grantor,privilege,grant_option FROM acl
    WHERE cursor COLLATE "C" > :'cursor' COLLATE "C"
      AND (strpos(lower(CASE WHEN grantee_oid=0 THEN 'PUBLIC' ELSE grantee END),lower(:'needle'))>0
           OR strpos(lower(grantor),lower(:'needle'))>0)
    ORDER BY grantee_oid,grantor_oid,privilege COLLATE "C" LIMIT %d
)
SELECT pg_catalog.json_build_object(
    'system_identifier', ctl.system_identifier::text,
    'grants', COALESCE((SELECT pg_catalog.json_agg(sample ORDER BY grantee_oid,grantor_oid,privilege COLLATE "C") FROM sample), '[]'::json)
)
FROM pg_catalog.pg_control_system() ctl CROSS JOIN target
`, databaseCatalogPageSize+1)

func queryPostgresAccessCatalog(ctx context.Context, source postgresInventorySource, work databaseCatalogWork) (*databaseCatalogPage, error) {
	selection := work.databaseCatalogSelection
	statement := postgresRolesStatement
	variables := []string{"needle=" + work.Filter, "cursor=" + work.After}
	switch selection.kind() {
	case postgresDatabasesView:
		return queryPostgresCatalog(ctx, source, work.Filter, work.After)
	case postgresMembershipsView:
		statement = postgresMembershipsStatement
	case postgresGrantsView, postgresEffectiveView:
		statement = postgresGrantsStatement
		if selection.kind() == postgresEffectiveView {
			statement = postgresEffectiveStatement
		}
		variables = append(variables, "database_oid="+strconv.FormatUint(uint64(selection.DatabaseOID), 10), "database_name="+selection.DatabaseName)
	}
	output, err := runPostgresInventoryQuery(ctx, source, statement, variables...)
	if err != nil {
		return nil, err
	}
	var observed struct {
		SystemID    string                     `json:"system_identifier"`
		Roles       *[]postgresRole            `json:"roles"`
		Grants      *[]postgresGrant           `json:"grants"`
		Memberships *[]postgresMembership      `json:"memberships"`
		Effective   *[]postgresEffectiveAccess `json:"effective"`
	}
	if decodePostgresInventoryQuery(output, &observed) != nil || observed.SystemID != source.SystemID {
		return nil, errObservation
	}
	page := &databaseCatalogPage{Roles: observed.Roles, Grants: observed.Grants, Memberships: observed.Memberships, Effective: observed.Effective}
	switch selection.kind() {
	case postgresRolesView:
		page.More = trimPostgresCatalogPage(page.Roles)
	case postgresGrantsView:
		page.More = trimPostgresCatalogPage(page.Grants)
	case postgresMembershipsView:
		page.More = trimPostgresCatalogPage(page.Memberships)
	case postgresEffectiveView:
		page.More = trimPostgresCatalogPage(page.Effective)
	}
	if !page.matches(selection, work.After, work.Filter) {
		return nil, errObservation
	}
	return page, nil
}

func trimPostgresCatalogPage[T any](rows *[]T) bool {
	if rows == nil || len(*rows) != databaseCatalogPageSize+1 {
		return false
	}
	*rows = (*rows)[:databaseCatalogPageSize]
	return true
}
