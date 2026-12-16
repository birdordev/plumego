package localruntime

import "fmt"

type postgresMembership struct {
	RoleOID    uint32 `json:"role_oid"`
	Role       string `json:"role"`
	MemberOID  uint32 `json:"member_oid"`
	Member     string `json:"member"`
	GrantorOID uint32 `json:"grantor_oid"`
	Grantor    string `json:"grantor"`
	Admin      bool   `json:"admin_option"`
	Inherit    *bool  `json:"inherit_option,omitempty"`
	Set        *bool  `json:"set_option,omitempty"`
}

func (membership postgresMembership) cursor() string {
	return fmt.Sprintf("%010d/%010d/%010d", membership.RoleOID, membership.MemberOID, membership.GrantorOID)
}

type postgresEffectiveAccess struct {
	RoleOID   uint32            `json:"role_oid"`
	Role      string            `json:"role"`
	Login     bool              `json:"login"`
	Connect   postgresPrivilege `json:"connect"`
	Create    postgresPrivilege `json:"create"`
	Temporary postgresPrivilege `json:"temporary"`
}

type postgresPrivilege struct {
	Allowed     bool `json:"allowed"`
	GrantOption bool `json:"grant_option"`
}

func (page databaseCatalogPage) matchesAccessDetails(selection databaseCatalogSelection, after string) bool {
	if page.Databases != nil || page.Roles != nil || page.Grants != nil {
		return false
	}
	switch selection.kind() {
	case postgresMembershipsView:
		if page.Memberships == nil || page.Effective != nil || !validPostgresAccessCount(len(*page.Memberships), page.More) {
			return false
		}
		for _, edge := range *page.Memberships {
			if edge.RoleOID == 0 || edge.MemberOID == 0 || edge.RoleOID == edge.MemberOID || edge.GrantorOID == 0 ||
				edge.cursor() <= after || edge.Role == "" || edge.Member == "" || edge.Grantor == "" ||
				!validDatabaseCatalogText(edge.Role) || !validDatabaseCatalogText(edge.Member) || !validDatabaseCatalogText(edge.Grantor) ||
				(edge.Inherit == nil) != (edge.Set == nil) {
				return false
			}
			after = edge.cursor()
		}
		return true
	case postgresEffectiveView:
		if page.Effective == nil || page.Memberships != nil || !validPostgresAccessCount(len(*page.Effective), page.More) {
			return false
		}
		ids := make(map[uint32]struct{}, len(*page.Effective))
		for _, access := range *page.Effective {
			_, duplicate := ids[access.RoleOID]
			if access.RoleOID == 0 || duplicate || access.Role <= after || !validDatabaseCatalogText(access.Role) {
				return false
			}
			ids[access.RoleOID] = struct{}{}
			after = access.Role
		}
		return true
	default:
		return false
	}
}

var postgresMembershipsStatement = fmt.Sprintf(`
WITH edges AS (
    SELECT m.roleid::bigint AS role_oid, pg_catalog.pg_get_userbyid(m.roleid)::text AS role,
           m.member::bigint AS member_oid, pg_catalog.pg_get_userbyid(m.member)::text AS member,
           m.grantor::bigint AS grantor_oid, pg_catalog.pg_get_userbyid(m.grantor)::text AS grantor,
           m.admin_option, (pg_catalog.to_jsonb(m)->>'inherit_option')::boolean AS inherit_option,
           (pg_catalog.to_jsonb(m)->>'set_option')::boolean AS set_option,
           lpad(m.roleid::text,10,'0')||'/'||lpad(m.member::text,10,'0')||'/'||lpad(m.grantor::text,10,'0') AS cursor
    FROM pg_catalog.pg_auth_members m
), sample AS (
    SELECT role_oid,role,member_oid,member,grantor_oid,grantor,admin_option,inherit_option,set_option
    FROM edges WHERE cursor COLLATE "C" > :'cursor' COLLATE "C"
      AND (strpos(lower(role),lower(:'needle'))>0 OR strpos(lower(member),lower(:'needle'))>0
           OR strpos(lower(grantor),lower(:'needle'))>0)
    ORDER BY role_oid,member_oid,grantor_oid LIMIT %d
)
SELECT pg_catalog.json_build_object(
    'system_identifier',ctl.system_identifier::text,
    'memberships',COALESCE((SELECT pg_catalog.json_agg(sample ORDER BY role_oid,member_oid,grantor_oid) FROM sample),'[]'::json)
)
FROM pg_catalog.pg_control_system() ctl
`, databaseCatalogPageSize+1)

var postgresEffectiveStatement = fmt.Sprintf(`
WITH target AS (
    SELECT oid FROM pg_catalog.pg_database
    WHERE oid=:'database_oid'::oid AND datname::text=:'database_name' AND NOT datistemplate
), names AS (
    SELECT oid,rolname::text AS role,rolcanlogin AS login FROM pg_catalog.pg_roles
    WHERE rolname::text COLLATE "C" > :'cursor' COLLATE "C" AND strpos(lower(rolname::text),lower(:'needle'))>0
    ORDER BY rolname::text COLLATE "C" LIMIT %d
), sample AS (
    SELECT n.oid::bigint AS role_oid,n.role,n.login,
           pg_catalog.json_build_object('allowed',pg_catalog.has_database_privilege(n.oid,t.oid,'CONNECT'),
             'grant_option',pg_catalog.has_database_privilege(n.oid,t.oid,'CONNECT WITH GRANT OPTION')) AS connect,
           pg_catalog.json_build_object('allowed',pg_catalog.has_database_privilege(n.oid,t.oid,'CREATE'),
             'grant_option',pg_catalog.has_database_privilege(n.oid,t.oid,'CREATE WITH GRANT OPTION')) AS create,
           pg_catalog.json_build_object('allowed',pg_catalog.has_database_privilege(n.oid,t.oid,'TEMPORARY'),
             'grant_option',pg_catalog.has_database_privilege(n.oid,t.oid,'TEMPORARY WITH GRANT OPTION')) AS temporary
    FROM names n CROSS JOIN target t
)
SELECT pg_catalog.json_build_object(
    'system_identifier',ctl.system_identifier::text,
    'effective',COALESCE((SELECT pg_catalog.json_agg(sample ORDER BY role COLLATE "C") FROM sample),'[]'::json)
)
FROM pg_catalog.pg_control_system() ctl CROSS JOIN target
`, databaseCatalogPageSize+1)
