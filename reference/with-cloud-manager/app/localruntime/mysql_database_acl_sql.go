package localruntime

import (
	"encoding/hex"
	"fmt"
	"strings"
)

func mysqlACLMask() string {
	terms := make([]string, len(mysqlSchemaPrivilegeColumns))
	for i, privilege := range mysqlSchemaPrivilegeColumns {
		terms[i] = fmt.Sprintf("IF(d.%s='Y',%d,0)", privilege.column, 1<<i)
	}
	return strings.Join(terms, "+")
}

const mysqlACLPlanTarget = `SELECT t.database_name, t.account_user, t.account_host, t.privilege,
	%s AS before_mask
	FROM JSON_TABLE(CONVERT(UNHEX('%s') USING utf8mb4), '$[*]' COLUMNS (
		database_name VARCHAR(64) PATH '$.database', account_user VARCHAR(32) PATH '$.user',
		account_host VARCHAR(255) PATH '$.host', privilege VARCHAR(12) PATH '$.privilege'
	)) t %s
	WHERE %s AND @@GLOBAL.partial_revokes=0 AND %s`

const mysqlACLJoin = `
LEFT JOIN mysql.db d ON BINARY d.Db=BINARY REPLACE(t.database_name,'_',CONCAT(CHAR(92),'_'))
  AND BINARY d.User=BINARY t.account_user AND BINARY LOWER(d.Host)=BINARY t.account_host
`

const mysqlACLTargetEligible = `
	COALESCE(d.Grant_priv,'N')='N'
	AND BINARY CURRENT_USER() <> BINARY CONCAT(t.account_user,'@',t.account_host)
	AND EXISTS (SELECT 1 FROM information_schema.SCHEMATA WHERE BINARY SCHEMA_NAME=BINARY t.database_name)
	AND EXISTS (SELECT 1 FROM mysql.user u WHERE BINARY u.User=BINARY t.account_user
	    AND BINARY LOWER(u.Host)=BINARY t.account_host)
`

func mysqlACLPlansSQL(encoded string) string {
	targets := fmt.Sprintf(mysqlACLPlanTarget, mysqlACLMask(), encoded, mysqlACLJoin, mysqlServerWritable, mysqlACLTargetEligible)
	return fmt.Sprintf(`
WITH eligible AS (%s)
SELECT /*+ MAX_EXECUTION_TIME(4000) */ JSON_OBJECT('server_uuid',@@GLOBAL.server_uuid,'bindings',COALESCE((
    SELECT JSON_ARRAYAGG(JSON_OBJECT('database',database_name,'user',account_user,'host',account_host,
        'privilege',privilege,'before',before_mask)) FROM eligible
),JSON_ARRAY()))
`, targets)
}

func mysqlACLMatchSQL(target mysqlACLTarget, expected uint32) string {
	return fmt.Sprintf(`SELECT 1 FROM (SELECT '%s' AS database_name,'%s' AS account_user,'%s' AS account_host) t
	%s WHERE %s AND (%s)=%d`, target.Database, target.User, target.Host, mysqlACLJoin, mysqlACLTargetEligible, mysqlACLMask(), expected)
}

func mysqlACLMutationSQL(source mysqlInventorySource, binding mysqlACLBinding, action string) string {
	verb, separator := "GRANT", "TO"
	if action == mysqlDatabaseACLRevoke {
		verb, separator = "REVOKE", "FROM"
	}
	database := strings.ReplaceAll(binding.Database, "_", `\_`)
	statement := fmt.Sprintf("%s %s ON `%s`.* %s '%s'@'%s'", verb, binding.Privilege, database, separator, binding.User, binding.Host)
	return fmt.Sprintf(`
SET SESSION lock_wait_timeout=3;
SET @plumego_allowed = (BINARY @@GLOBAL.server_uuid='%s' AND @@GLOBAL.partial_revokes=0 AND %s AND EXISTS (%s));
SET @plumego_statement = IF(@plumego_allowed, CONVERT(UNHEX('%s') USING utf8mb4), 'DO 0');
PREPARE plumego_acl FROM @plumego_statement;
EXECUTE plumego_acl;
DEALLOCATE PREPARE plumego_acl;
SELECT IF(@plumego_allowed, 'committed', 'not_sent');
`, source.ServerUUID, mysqlServerWritable, mysqlACLMatchSQL(binding.mysqlACLTarget, binding.Before),
		hex.EncodeToString([]byte(statement)))
}
