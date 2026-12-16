package localruntime

import "fmt"

func mysqlObjectGrantSQL(user, host, database, after, configuration, configuredRoles string) string {
	return mysqlRoleGraphSQL(user, host, database, configuredRoles) + fmt.Sprintf(`,
subjects AS (
    SELECT BINARY account_user AS account_user,BINARY account_host AS account_host,1 AS direct,1 AS active_on_login,0 AS via_mandatory
    FROM selected
    UNION ALL
    SELECT r.role_user,r.role_host,0,r.active_on_login,r.via_mandatory FROM collapsed r
    WHERE NOT EXISTS (SELECT 1 FROM selected a WHERE BINARY a.account_user=r.role_user AND BINARY a.account_host=r.role_host)
), object_privileges AS (
    SELECT 'table' AS kind,BINARY t.Table_name AS object_name,BINARY '' AS column_name,
        BINARY t.User AS account_user,BINARY LOWER(t.Host) AS account_host,CAST(t.Table_priv AS CHAR) AS privileges,0 AS grant_option
    FROM mysql.tables_priv t JOIN schema_key s ON BINARY t.Db=BINARY s.literal_db
    WHERE t.Table_priv<>''
    UNION ALL
    SELECT 'column',BINARY c.Table_name,BINARY c.Column_name,BINARY c.User,BINARY LOWER(c.Host),
        CAST(c.Column_priv AS CHAR),COALESCE(FIND_IN_SET('Grant',t.Table_priv),0)>0
    FROM mysql.columns_priv c JOIN schema_key s ON BINARY c.Db=BINARY s.literal_db
    LEFT JOIN mysql.tables_priv t ON BINARY t.Db=BINARY c.Db AND BINARY t.Table_name=BINARY c.Table_name
      AND BINARY t.User=BINARY c.User AND BINARY LOWER(t.Host)=BINARY LOWER(c.Host)
    WHERE c.Column_priv<>''
    UNION ALL
    SELECT LOWER(p.Routine_type),BINARY p.Routine_name,BINARY '',BINARY p.User,BINARY LOWER(p.Host),
        CAST(p.Proc_priv AS CHAR),0
    FROM mysql.procs_priv p JOIN schema_key s ON BINARY p.Db=BINARY s.literal_db
    WHERE p.Proc_priv<>''
), grant_rows AS (
    SELECT p.*,s.direct,s.active_on_login,s.via_mandatory,
        CONCAT(p.kind,'/',LOWER(HEX(p.object_name)),'/',LOWER(HEX(p.column_name)),'/',
            LOWER(HEX(p.account_user)),'/',LOWER(HEX(p.account_host))) AS cursor_key
    FROM object_privileges p JOIN subjects s USING (account_user,account_host)
), sample AS (
    SELECT * FROM grant_rows WHERE BINARY cursor_key>UNHEX('%s') ORDER BY BINARY cursor_key LIMIT %d
)
SELECT /*+ MAX_EXECUTION_TIME(4000) */ JSON_OBJECT(
    'server_uuid',@@GLOBAL.server_uuid,
    'same_configuration',IF(BINARY @@GLOBAL.mandatory_roles=UNHEX('%s'),CAST('true' AS JSON),CAST('false' AS JSON)),
    'account_exists',EXISTS (SELECT 1 FROM selected),
    'rows',COALESCE((SELECT JSON_ARRAYAGG(JSON_OBJECT(
        'kind',kind,'object',CONVERT(object_name USING utf8mb4),'column',CONVERT(column_name USING utf8mb4),
        'user',CONVERT(account_user USING utf8mb4),'host',CONVERT(account_host USING utf8mb4),
        'privileges',privileges,'grant_option',IF(grant_option,CAST('true' AS JSON),CAST('false' AS JSON)),
        'direct',IF(direct,CAST('true' AS JSON),CAST('false' AS JSON)),
        'active_on_login',IF(active_on_login,CAST('true' AS JSON),CAST('false' AS JSON)),
        'via_mandatory',IF(via_mandatory,CAST('true' AS JSON),CAST('false' AS JSON))
    )) FROM sample),JSON_ARRAY())
)
`, after, databaseCatalogPageSize+1, configuration)
}
