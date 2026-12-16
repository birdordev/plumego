package localruntime

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	mysqlGrantsView        = "mysql-grants"
	maxMySQLGrantDatabases = 16
	maxMySQLGrantUserBytes = 96
	maxMySQLGrantHostBytes = 255
)

var mysqlGrantCursorPattern = regexp.MustCompile(`^[a-f0-9]{0,192}/[a-f0-9]{0,510}$`)

var mysqlSchemaPrivilegeColumns = [...]struct{ name, column string }{
	{"ALTER", "Alter_priv"},
	{"ALTER ROUTINE", "Alter_routine_priv"},
	{"CREATE", "Create_priv"},
	{"CREATE ROUTINE", "Create_routine_priv"},
	{"CREATE TEMPORARY TABLES", "Create_tmp_table_priv"},
	{"CREATE VIEW", "Create_view_priv"},
	{"DELETE", "Delete_priv"},
	{"DROP", "Drop_priv"},
	{"EVENT", "Event_priv"},
	{"EXECUTE", "Execute_priv"},
	{"INDEX", "Index_priv"},
	{"INSERT", "Insert_priv"},
	{"LOCK TABLES", "Lock_tables_priv"},
	{"REFERENCES", "References_priv"},
	{"SELECT", "Select_priv"},
	{"SHOW VIEW", "Show_view_priv"},
	{"TRIGGER", "Trigger_priv"},
	{"UPDATE", "Update_priv"},
}

type MySQLSchemaGrant struct {
	User        string   `json:"user"`
	Host        string   `json:"host"`
	Privileges  []string `json:"privileges"`
	GrantOption bool     `json:"grant_option"`
}

func (grant MySQLSchemaGrant) cursor() string {
	return hex.EncodeToString([]byte(grant.User)) + "/" + hex.EncodeToString([]byte(grant.Host))
}

func validMySQLGrantDatabases(databases []string) bool {
	if len(databases) > maxMySQLGrantDatabases {
		return false
	}
	for index, name := range databases {
		if !validManagedMySQLDatabase(name) || slices.Contains(databases[:index], name) {
			return false
		}
	}
	return true
}

func validMySQLGrantRows(rows []MySQLSchemaGrant, after string) bool {
	for _, row := range rows {
		key := row.cursor()
		if key <= after ||
			len(row.User) > maxMySQLGrantUserBytes || len(row.Host) > maxMySQLGrantHostBytes ||
			!utf8.ValidString(row.User) || !utf8.ValidString(row.Host) || strings.ContainsRune(row.User, 0) || strings.ContainsRune(row.Host, 0) {
			return false
		}
		if !validMySQLPrivileges(row.Privileges) {
			return false
		}
		after = key
	}
	return true
}

func validMySQLPrivileges(privileges []string) bool {
	if privileges == nil || len(privileges) > len(mysqlSchemaPrivilegeColumns) {
		return false
	}
	previous := ""
	for _, privilege := range privileges {
		if privilege <= previous || !slices.ContainsFunc(mysqlSchemaPrivilegeColumns[:], func(field struct{ name, column string }) bool {
			return field.name == privilege
		}) {
			return false
		}
		previous = privilege
	}
	return true
}

const mysqlGrantCatalogSQL = `
WITH target AS (
	SELECT CONVERT(UNHEX('%s') USING utf8mb4) AS schema_name
), sample AS (
	SELECT User AS account_user, Host AS account_host, Grant_priv,
	       CONCAT_WS(',', %s) AS privileges,
	       CONCAT(LOWER(HEX(User)), '/', LOWER(HEX(Host))) AS cursor_key
	FROM mysql.db JOIN target
	  ON BINARY Db=BINARY IF(@@GLOBAL.partial_revokes, schema_name, REPLACE(schema_name, '_', CONCAT(CHAR(92), '_')))
	WHERE BINARY CONCAT(LOWER(HEX(User)), '/', LOWER(HEX(Host))) > UNHEX('%s')
	  AND (LOCATE(BINARY LOWER(CONVERT(UNHEX('%s') USING utf8mb4)), BINARY LOWER(CONVERT(User USING utf8mb4))) > 0
	    OR LOCATE(BINARY LOWER(CONVERT(UNHEX('%s') USING utf8mb4)), BINARY LOWER(CONVERT(Host USING utf8mb4))) > 0)
	ORDER BY BINARY cursor_key LIMIT %d
)
SELECT /*+ MAX_EXECUTION_TIME(4000) */ JSON_OBJECT(
	'server_uuid',@@GLOBAL.server_uuid,
	'grants',COALESCE((SELECT JSON_ARRAYAGG(JSON_OBJECT(
		'user',account_user,'host',account_host,'privileges',privileges,
		'grant_option',IF(Grant_priv='Y',CAST('true' AS JSON),CAST('false' AS JSON))
	)) FROM sample),JSON_ARRAY())
)`

func checkMySQLGrantDatabase(ctx context.Context, source mysqlInventorySource, database string) error {
	if !slices.Contains(source.GrantDatabases, database) {
		return ErrConflict
	}
	schema := hex.EncodeToString([]byte(database))
	exists := fmt.Sprintf(`SELECT BINARY @@GLOBAL.server_uuid='%s' AND EXISTS(
        SELECT 1 FROM information_schema.SCHEMATA WHERE BINARY SCHEMA_NAME=UNHEX('%s'))`, source.ServerUUID, schema)
	present, err := runMySQLRead(ctx, source, exists)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(present)) != "1" {
		return ErrConflict
	}
	return nil
}

func mysqlPrivilegeProjection(prefix string) string {
	expressions := make([]string, 0, len(mysqlSchemaPrivilegeColumns))
	for _, field := range mysqlSchemaPrivilegeColumns {
		expressions = append(expressions, fmt.Sprintf("IF(%s%s='Y','%s',NULL)", prefix, field.column, field.name))
	}
	return strings.Join(expressions, ",")
}

func queryMySQLGrantCatalog(ctx context.Context, source mysqlInventorySource, work databaseCatalogWork) (*databaseCatalogPage, error) {
	if err := checkMySQLGrantDatabase(ctx, source, work.DatabaseName); err != nil {
		return nil, err
	}
	schema := hex.EncodeToString([]byte(work.DatabaseName))
	filter := hex.EncodeToString([]byte(work.Filter))
	statement := fmt.Sprintf(mysqlGrantCatalogSQL, schema, mysqlPrivilegeProjection(""),
		hex.EncodeToString([]byte(work.After)), filter, filter, databaseCatalogPageSize+1)
	raw, err := runMySQLCommand(ctx, source, source.GrantOptions, statement)
	if err != nil {
		return nil, err
	}
	var result struct {
		ServerUUID string               `json:"server_uuid"`
		Grants     []mysqlGrantSnapshot `json:"grants"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || !utf8.Valid(raw) || result.ServerUUID != source.ServerUUID ||
		result.Grants == nil || len(result.Grants) > databaseCatalogPageSize+1 {
		return nil, errObservation
	}
	rows := make([]MySQLSchemaGrant, 0, len(result.Grants))
	for _, grant := range result.Grants {
		rows = append(rows, grant.grant())
	}
	slices.SortFunc(rows, func(a, b MySQLSchemaGrant) int { return strings.Compare(a.cursor(), b.cursor()) })
	if !validMySQLGrantRows(rows, work.After) {
		return nil, errObservation
	}
	more := len(rows) > databaseCatalogPageSize
	rows = rows[:min(databaseCatalogPageSize, len(rows))]
	return &databaseCatalogPage{MySQLGrants: &rows, More: more}, nil
}
