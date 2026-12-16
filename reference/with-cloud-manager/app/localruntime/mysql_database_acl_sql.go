package localruntime

import (
	"encoding/hex"
	"fmt"
	"strings"
)

type mysqlACLQueryScope struct {
	join     string
	mask     string
	eligible string
}

const mysqlACLPrincipalEligible = `
    BINARY CURRENT_USER()<>BINARY CONCAT(t.account_user,'@',t.account_host)
    AND EXISTS (SELECT 1 FROM mysql.user u WHERE BINARY u.User=BINARY t.account_user
        AND BINARY LOWER(u.Host)=BINARY t.account_host)
`

const mysqlACLObjectAccount = `BINARY d.Db=BINARY t.database_name
    AND BINARY d.User=BINARY t.account_user AND BINARY LOWER(d.Host)=BINARY t.account_host`

func mysqlACLQueryFor(kind string) mysqlACLQueryScope {
	switch kind {
	case "table":
		return mysqlACLQueryScope{
			join: `LEFT JOIN mysql.tables_priv d ON ` + mysqlACLObjectAccount + ` AND BINARY d.Table_name=BINARY t.object_name`,
			mask: `COALESCE(d.Table_priv+0,0)`,
			eligible: `COALESCE(FIND_IN_SET('Grant',d.Table_priv),0)=0
                AND EXISTS (SELECT 1 FROM information_schema.TABLES o
                    WHERE BINARY o.TABLE_SCHEMA=BINARY t.database_name AND BINARY o.TABLE_NAME=BINARY t.object_name)`,
		}
	case "column":
		return mysqlACLQueryScope{
			join: `LEFT JOIN mysql.columns_priv d ON ` + mysqlACLObjectAccount + ` AND BINARY d.Table_name=BINARY t.object_name
                    AND BINARY LOWER(d.Column_name)=BINARY LOWER(t.column_name)
                LEFT JOIN mysql.tables_priv parent ON BINARY parent.Db=BINARY t.database_name
                    AND BINARY parent.User=BINARY t.account_user AND BINARY LOWER(parent.Host)=BINARY t.account_host
                    AND BINARY parent.Table_name=BINARY t.object_name`,
			mask: `COALESCE(d.Column_priv+0,0)`,
			eligible: `COALESCE(FIND_IN_SET('Grant',parent.Table_priv),0)=0
                AND EXISTS (SELECT 1 FROM information_schema.COLUMNS o
                    WHERE BINARY o.TABLE_SCHEMA=BINARY t.database_name AND BINARY o.TABLE_NAME=BINARY t.object_name
                        AND BINARY o.COLUMN_NAME=BINARY t.column_name)`,
		}
	case "function", "procedure":
		return mysqlACLQueryScope{
			join: `LEFT JOIN mysql.procs_priv d ON ` + mysqlACLObjectAccount + `
                    AND BINARY LOWER(d.Routine_name)=BINARY LOWER(t.object_name) AND LOWER(d.Routine_type)=t.object_kind`,
			mask: `COALESCE(d.Proc_priv+0,0)`,
			eligible: `COALESCE(FIND_IN_SET('Grant',d.Proc_priv),0)=0
                AND EXISTS (SELECT 1 FROM information_schema.ROUTINES o
                    WHERE BINARY o.ROUTINE_SCHEMA=BINARY t.database_name AND BINARY o.ROUTINE_NAME=BINARY t.object_name
                        AND LOWER(o.ROUTINE_TYPE)=t.object_kind)`,
		}
	default:
		terms := make([]string, len(mysqlSchemaPrivilegeColumns))
		for i, privilege := range mysqlSchemaPrivilegeColumns {
			terms[i] = fmt.Sprintf("IF(d.%s='Y',%d,0)", privilege.column, 1<<i)
		}
		return mysqlACLQueryScope{
			join: `LEFT JOIN mysql.db d ON BINARY d.Db=BINARY REPLACE(t.database_name,'_',CONCAT(CHAR(92),'_'))
                 AND BINARY d.User=BINARY t.account_user AND BINARY LOWER(d.Host)=BINARY t.account_host`,
			mask: strings.Join(terms, "+"),
			eligible: `COALESCE(d.Grant_priv,'N')='N'
                AND EXISTS (SELECT 1 FROM information_schema.SCHEMATA WHERE BINARY SCHEMA_NAME=BINARY t.database_name)`,
		}
	}
}

func mysqlACLPlansSQL(encoded string, targets []mysqlACLTarget) string {
	kinds := make(map[string]bool, len(targets))
	branches := make([]string, 0, 4)
	for _, target := range targets {
		if kinds[target.Kind] {
			continue
		}
		kinds[target.Kind] = true
		scope := mysqlACLQueryFor(target.Kind)
		branches = append(branches, fmt.Sprintf(`
SELECT t.database_name, t.account_user, t.account_host, t.privilege, t.object_kind, t.object_name, t.column_name,
    CAST((%s) AS UNSIGNED) AS before_mask FROM candidates t %s
WHERE t.object_kind='%s' AND %s AND (t.object_kind<>'' OR @@GLOBAL.partial_revokes=0) AND %s AND %s
`, scope.mask, scope.join, target.Kind, mysqlServerWritable, mysqlACLPrincipalEligible, scope.eligible))
	}
	return fmt.Sprintf(`
WITH candidates AS (
    SELECT database_name,account_user,account_host,privilege,
        COALESCE(object_kind,'') AS object_kind,COALESCE(object_name,'') AS object_name,COALESCE(column_name,'') AS column_name
    FROM JSON_TABLE(CONVERT(UNHEX('%s') USING utf8mb4), '$[*]' COLUMNS (
        database_name VARCHAR(64) PATH '$.database', account_user VARCHAR(32) PATH '$.user',
        account_host VARCHAR(255) PATH '$.host', privilege VARCHAR(32) PATH '$.privilege',
        object_kind VARCHAR(12) PATH '$.object_kind', object_name VARCHAR(64) PATH '$.object', column_name VARCHAR(64) PATH '$.column'
    )) j
), eligible AS (%s)
SELECT /*+ MAX_EXECUTION_TIME(4000) */ JSON_OBJECT('server_uuid',@@GLOBAL.server_uuid,'bindings',COALESCE((
    SELECT JSON_ARRAYAGG(JSON_OBJECT('database',database_name,'user',account_user,'host',account_host,
        'privilege',privilege,'object_kind',object_kind,'object',object_name,'column',column_name,'before',before_mask)) FROM eligible
),JSON_ARRAY()))
`, encoded, strings.Join(branches, " UNION ALL "))
}

func mysqlACLMatchSQL(target mysqlACLTarget, expected uint32) string {
	scope := mysqlACLQueryFor(target.Kind)
	return fmt.Sprintf(`SELECT 1 FROM (SELECT '%s' AS database_name,'%s' AS account_user,'%s' AS account_host,
        '%s' AS object_kind, CONVERT(UNHEX('%s') USING utf8mb4) AS object_name,
        CONVERT(UNHEX('%s') USING utf8mb4) AS column_name) t
    %s WHERE %s AND %s AND (t.object_kind<>'' OR @@GLOBAL.partial_revokes=0) AND (%s)=%d`, target.Database, target.User, target.Host, target.Kind,
		hex.EncodeToString([]byte(target.Object)), hex.EncodeToString([]byte(target.Column)),
		scope.join, mysqlACLPrincipalEligible, scope.eligible, scope.mask, expected)
}

func mysqlACLGrantStatement(target mysqlACLTarget, action string) string {
	verb, separator := "GRANT", "TO"
	if action == mysqlDatabaseACLRevoke {
		verb, separator = "REVOKE", "FROM"
	}
	privilege := target.Privilege
	path := "`" + strings.ReplaceAll(target.Database, "_", `\_`) + "`.*"
	if target.Kind != "" {
		path = "`" + target.Database + "`.`" + strings.ReplaceAll(target.Object, "`", "``") + "`"
		switch target.Kind {
		case "column":
			privilege += " (`" + strings.ReplaceAll(target.Column, "`", "``") + "`)"
		case "function", "procedure":
			path = strings.ToUpper(target.Kind) + " " + path
		}
	}
	return fmt.Sprintf("%s %s ON %s %s '%s'@'%s'", verb, privilege, path, separator, target.User, target.Host)
}

func mysqlACLMutationSQL(source mysqlInventorySource, binding mysqlACLBinding, action string) string {
	statement := mysqlACLGrantStatement(binding.mysqlACLTarget, action)
	return fmt.Sprintf(`
SET SESSION lock_wait_timeout=3;
SET @plumego_allowed = (BINARY @@GLOBAL.server_uuid='%s' AND %s AND EXISTS (%s));
SET @plumego_statement = IF(@plumego_allowed, CONVERT(UNHEX('%s') USING utf8mb4), 'DO 0');
PREPARE plumego_acl FROM @plumego_statement;
EXECUTE plumego_acl;
DEALLOCATE PREPARE plumego_acl;
SELECT IF(@plumego_allowed, 'committed', 'not_sent');
`, source.ServerUUID, mysqlServerWritable, mysqlACLMatchSQL(binding.mysqlACLTarget, binding.Before),
		hex.EncodeToString([]byte(statement)))
}
