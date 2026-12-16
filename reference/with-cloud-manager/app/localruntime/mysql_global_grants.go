package localruntime

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

type MySQLGlobalGrant struct {
	Privileges  []string `json:"privileges"`
	Restricted  []string `json:"restricted"`
	GrantOption bool     `json:"grant_option"`
}

type mysqlGlobalGrantSnapshot struct {
	Privileges   string `json:"privileges"`
	Restrictions []struct {
		Database   string   `json:"Database"`
		Privileges []string `json:"Privileges"`
	} `json:"restrictions"`
	GrantOption bool `json:"grant_option"`
}

func (row *mysqlGlobalGrantSnapshot) grant(database string) *MySQLGlobalGrant {
	if row == nil {
		return nil
	}
	privileges := []string{}
	if row.Privileges != "" {
		privileges = strings.Split(row.Privileges, ",")
	}
	restricted := []string{}
	for _, restriction := range row.Restrictions {
		if restriction.Database == database {
			restricted = append(restricted, restriction.Privileges...)
		}
	}
	slices.Sort(restricted)
	return &MySQLGlobalGrant{Privileges: privileges, Restricted: slices.Compact(restricted), GrantOption: row.GrantOption}
}

func (g MySQLGlobalGrant) valid() bool {
	return validMySQLPrivileges(g.Privileges) && validMySQLPrivileges(g.Restricted)
}

func readMySQLGlobalGrants(ctx context.Context, source mysqlInventorySource, configuration, database string, access *MySQLRoleAccess) error {
	grants := map[string]**MySQLGlobalGrant{access.Direct.cursor(): &access.DirectGlobal}
	tuples := make([]string, 0, len(access.Roles)+1)
	tuples = append(tuples, mysqlGlobalGrantIdentity(access.Direct))
	for i := range access.Roles {
		role := &access.Roles[i]
		grants[role.cursor()] = &role.Global
		tuples = append(tuples, mysqlGlobalGrantIdentity(role.MySQLSchemaGrant))
	}
	statement := fmt.Sprintf(`
SELECT /*+ MAX_EXECUTION_TIME(4000) */ JSON_OBJECT(
    'server_uuid',@@GLOBAL.server_uuid,
    'same_configuration',IF(BINARY @@GLOBAL.mandatory_roles=UNHEX('%s'),CAST('true' AS JSON),CAST('false' AS JSON)),
    'sources',COALESCE(JSON_ARRAYAGG(JSON_OBJECT(
        'user',account_user,'host',account_host,'privileges',privileges,
        'grant_option',IF(grant_option,CAST('true' AS JSON),CAST('false' AS JSON)),'restrictions',restrictions
    )),JSON_ARRAY())
)
FROM plumego_privilege_inventory.global_sources
WHERE (BINARY account_user,BINARY account_host) IN (%s)
`, hex.EncodeToString([]byte(configuration)), strings.Join(tuples, ","))
	raw, err := runMySQLCommand(ctx, source, source.GrantOptions, statement)
	if err != nil {
		return err
	}
	var result struct {
		ServerUUID        string `json:"server_uuid"`
		SameConfiguration bool   `json:"same_configuration"`
		Sources           []struct {
			User string `json:"user"`
			Host string `json:"host"`
			mysqlGlobalGrantSnapshot
		} `json:"sources"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || !utf8.Valid(raw) || result.ServerUUID != source.ServerUUID ||
		!result.SameConfiguration || len(result.Sources) != len(grants) {
		return errObservation
	}
	for _, row := range result.Sources {
		key := (MySQLSchemaGrant{User: row.User, Host: row.Host}).cursor()
		output, exists := grants[key]
		grant := row.grant(database)
		if !exists || row.Restrictions == nil || !grant.valid() {
			return errObservation
		}
		*output = grant
		delete(grants, key)
	}
	return nil
}

func mysqlGlobalGrantIdentity(account MySQLSchemaGrant) string {
	return fmt.Sprintf("(UNHEX('%s'),UNHEX('%s'))", hex.EncodeToString([]byte(account.User)), hex.EncodeToString([]byte(account.Host)))
}
