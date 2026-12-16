package localruntime

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const mysqlRoleAccessView = "mysql-role-access"
const maxMySQLRoleAccounts = 16

type MySQLRoleAccess struct {
	DirectGlobal             *MySQLGlobalGrant      `json:"direct_global,omitempty"`
	Direct                   MySQLSchemaGrant       `json:"direct"`
	Roles                    []MySQLRoleAccessEntry `json:"roles"`
	ActivateAllOnLogin       bool                   `json:"activate_all_on_login"`
	MandatoryRolesConfigured bool                   `json:"mandatory_roles_configured"`
	MandatoryRolesAnalyzed   bool                   `json:"mandatory_roles_analyzed,omitempty"`
}

type MySQLRoleAccessEntry struct {
	MySQLSchemaGrant
	Global           *MySQLGlobalGrant `json:"global,omitempty"`
	DirectMembership bool              `json:"direct_membership"`
	ActiveOnLogin    bool              `json:"active_on_login"`
	Mandatory        bool              `json:"mandatory,omitempty"`
	ViaMandatory     bool              `json:"via_mandatory,omitempty"`
}

type mysqlGrantSnapshot struct {
	User        string `json:"user"`
	Host        string `json:"host"`
	Privileges  string `json:"privileges"`
	GrantOption bool   `json:"grant_option"`
}

func (row mysqlGrantSnapshot) grant() MySQLSchemaGrant {
	privileges := []string{}
	if row.Privileges != "" {
		privileges = strings.Split(row.Privileges, ",")
	}
	return MySQLSchemaGrant{User: row.User, Host: row.Host, Privileges: privileges, GrantOption: row.GrantOption}
}

func validMySQLRoleAccount(account string) bool {
	user, host, ok := strings.Cut(account, "@")
	return ok && len(account) <= 256 && mysqlACLUser.MatchString(user) && mysqlACLHost.MatchString(host)
}

func validMySQLRoleAccounts(accounts []string) bool {
	if len(accounts) > maxMySQLRoleAccounts {
		return false
	}
	for i, account := range accounts {
		if !validMySQLRoleAccount(account) || slices.Contains(accounts[:i], account) {
			return false
		}
	}
	return true
}

func (access MySQLRoleAccess) matches(account, after string, more bool) bool {
	if access.Direct.User+"@"+access.Direct.Host != account || !validMySQLRoleAccount(account) ||
		!validMySQLGrantRows([]MySQLSchemaGrant{access.Direct}, "") || access.Roles == nil ||
		!validPostgresAccessCount(len(access.Roles), more) {
		return false
	}
	if access.DirectGlobal != nil && !access.DirectGlobal.valid() {
		return false
	}
	rows := make([]MySQLSchemaGrant, 0, len(access.Roles))
	for _, role := range access.Roles {
		if role.cursor() == access.Direct.cursor() || access.ActivateAllOnLogin && !role.ActiveOnLogin ||
			role.Mandatory && !role.ViaMandatory || role.ViaMandatory && (!access.MandatoryRolesAnalyzed || !access.MandatoryRolesConfigured) {
			return false
		}
		if (role.Global != nil) != (access.DirectGlobal != nil) || role.Global != nil && !role.Global.valid() {
			return false
		}
		rows = append(rows, role.MySQLSchemaGrant)
	}
	return validMySQLGrantRows(rows, after)
}

func queryMySQLRoleCatalog(ctx context.Context, source mysqlInventorySource, work databaseCatalogWork) (*databaseCatalogPage, error) {
	if !slices.Contains(source.RoleAccounts, work.Filter) {
		return nil, ErrConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 16*time.Second)
	defer cancel()
	configuration, mandatory, err := readMySQLMandatoryRoles(ctx, source, work.DatabaseName)
	if err != nil {
		return nil, err
	}
	user, host, _ := strings.Cut(work.Filter, "@")
	toHex := func(value string) string { return hex.EncodeToString([]byte(value)) }
	statement := mysqlRoleCatalogSQL(toHex(user), toHex(host), toHex(work.DatabaseName), toHex(work.After), toHex(configuration), hex.EncodeToString(mandatory))
	raw, err := runMySQLCommand(ctx, source, source.GrantOptions, statement)
	if err != nil {
		return nil, err
	}
	var result struct {
		SameConfiguration        bool                `json:"same_configuration"`
		ServerUUID               string              `json:"server_uuid"`
		Direct                   *mysqlGrantSnapshot `json:"direct"`
		ActivateAllOnLogin       bool                `json:"activate_all_on_login"`
		MandatoryRolesConfigured bool                `json:"mandatory_roles_configured"`
		Roles                    []struct {
			mysqlGrantSnapshot
			DirectMembership bool `json:"direct_membership"`
			ActiveOnLogin    bool `json:"active_on_login"`
			Mandatory        bool `json:"mandatory"`
			ViaMandatory     bool `json:"via_mandatory"`
		} `json:"roles"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || !utf8.Valid(raw) || result.ServerUUID != source.ServerUUID ||
		!result.SameConfiguration || result.Direct == nil || result.Roles == nil || len(result.Roles) > databaseCatalogPageSize+1 {
		return nil, errObservation
	}
	roles := make([]MySQLRoleAccessEntry, 0, len(result.Roles))
	for _, role := range result.Roles {
		roles = append(roles, MySQLRoleAccessEntry{MySQLSchemaGrant: role.grant(),
			DirectMembership: role.DirectMembership, ActiveOnLogin: role.ActiveOnLogin, Mandatory: role.Mandatory, ViaMandatory: role.ViaMandatory})
	}
	slices.SortFunc(roles, func(a, b MySQLRoleAccessEntry) int { return strings.Compare(a.cursor(), b.cursor()) })
	more := len(roles) > databaseCatalogPageSize
	access := MySQLRoleAccess{Direct: result.Direct.grant(), Roles: roles[:min(databaseCatalogPageSize, len(roles))],
		ActivateAllOnLogin: result.ActivateAllOnLogin, MandatoryRolesConfigured: result.MandatoryRolesConfigured, MandatoryRolesAnalyzed: true}
	if source.GlobalGrantCatalog {
		if err := readMySQLGlobalGrants(ctx, source, configuration, work.DatabaseName, &access); err != nil {
			return nil, err
		}
	}
	if !access.matches(work.Filter, work.After, more) {
		return nil, errObservation
	}
	return &databaseCatalogPage{MySQLRoleAccess: &access, More: more}, nil
}
