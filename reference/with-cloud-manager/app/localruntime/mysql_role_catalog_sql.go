package localruntime

import "fmt"

func mysqlRoleGraphSQL(user, host, database, configuredRoles string) string {
	return fmt.Sprintf(`
WITH RECURSIVE selected AS (
    SELECT User AS account_user, LOWER(Host) AS account_host
    FROM mysql.user WHERE BINARY User=UNHEX('%s') AND BINARY LOWER(Host)=UNHEX('%s')
), schema_key AS (
    SELECT IF(@@GLOBAL.partial_revokes, name, REPLACE(name,'_',CONCAT(CHAR(92),'_'))) AS db, name AS literal_db
    FROM (SELECT CONVERT(UNHEX('%s') USING utf8mb4) AS name) AS requested_schema
), explicit_roles AS (
    SELECT BINARY e.FROM_USER AS role_user, BINARY LOWER(e.FROM_HOST) AS role_host
    FROM mysql.role_edges e JOIN selected a
      ON BINARY e.TO_USER=BINARY a.account_user AND BINARY LOWER(e.TO_HOST)=BINARY a.account_host
), native_mandatory_roles AS (
    SELECT BINARY ROLE_NAME AS role_user, BINARY LOWER(ROLE_HOST) AS role_host
    FROM information_schema.APPLICABLE_ROLES
    WHERE IS_MANDATORY='YES'
), mandatory_roles AS (
    SELECT role_user,role_host FROM native_mandatory_roles
    UNION DISTINCT
    SELECT BINARY u.User,BINARY LOWER(u.Host)
    FROM JSON_TABLE(CONVERT(UNHEX('%s') USING utf8mb4), '$[*]' COLUMNS (
        role_user VARCHAR(32) PATH '$.user', role_host VARCHAR(255) PATH '$.host'
    )) c JOIN mysql.user u ON BINARY u.User=BINARY c.role_user AND BINARY LOWER(u.Host)=BINARY c.role_host
    WHERE EXISTS (SELECT 1 FROM native_mandatory_roles n
        WHERE CONVERT(n.role_user USING utf8mb4) COLLATE utf8mb4_0900_ai_ci=c.role_user COLLATE utf8mb4_0900_ai_ci
          AND n.role_host=BINARY c.role_host)
), root_roles AS (
    SELECT role_user,role_host,0 AS via_mandatory FROM explicit_roles
    UNION DISTINCT
    SELECT role_user,role_host,1 AS via_mandatory FROM mandatory_roles
), reachable(role_user,role_host,active_on_login,via_mandatory) AS (
    SELECT r.role_user,r.role_host,
        IF(@@GLOBAL.activate_all_roles_on_login OR EXISTS (
            SELECT 1 FROM mysql.default_roles dr
            WHERE BINARY dr.USER=BINARY a.account_user AND BINARY LOWER(dr.HOST)=BINARY a.account_host
              AND BINARY dr.DEFAULT_ROLE_USER=BINARY r.role_user
              AND BINARY LOWER(dr.DEFAULT_ROLE_HOST)=BINARY r.role_host
        ),1,0),r.via_mandatory
    FROM root_roles r CROSS JOIN selected a
    WHERE BINARY r.role_user<>BINARY a.account_user OR BINARY r.role_host<>BINARY a.account_host
    UNION DISTINCT
    SELECT BINARY e.FROM_USER,BINARY LOWER(e.FROM_HOST),r.active_on_login,r.via_mandatory
    FROM reachable r JOIN mysql.role_edges e
      ON BINARY e.TO_USER=BINARY r.role_user AND BINARY LOWER(e.TO_HOST)=BINARY r.role_host
), collapsed AS (
    SELECT BINARY role_user AS role_user,BINARY role_host AS role_host,
        MAX(active_on_login) AS active_on_login,MAX(via_mandatory) AS via_mandatory
    FROM reachable GROUP BY BINARY role_user,BINARY role_host
)`, user, host, database, configuredRoles)
}

func mysqlRoleCatalogSQL(user, host, database, after, configuration, configuredRoles string) string {
	privileges := mysqlPrivilegeProjection("d.")
	return mysqlRoleGraphSQL(user, host, database, configuredRoles) + fmt.Sprintf(`,
sample AS (
    SELECT CONVERT(r.role_user USING utf8mb4) AS role_user, CONVERT(r.role_host USING utf8mb4) AS role_host,
        r.active_on_login,r.via_mandatory,
        EXISTS (SELECT 1 FROM mandatory_roles m WHERE BINARY m.role_user=r.role_user AND BINARY m.role_host=r.role_host) AS mandatory,
        EXISTS (SELECT 1 FROM explicit_roles e WHERE BINARY e.role_user=r.role_user AND BINARY e.role_host=r.role_host) AS direct_membership,
        CONCAT_WS(',',%s) AS privileges, COALESCE(d.Grant_priv,'N') AS grant_option,
        CONCAT(LOWER(HEX(r.role_user)),'/',LOWER(HEX(r.role_host))) AS cursor_key
    FROM collapsed r CROSS JOIN schema_key s LEFT JOIN mysql.db d
      ON BINARY d.Db=BINARY s.db AND BINARY d.User=r.role_user AND BINARY LOWER(d.Host)=r.role_host
    WHERE BINARY CONCAT(LOWER(HEX(r.role_user)),'/',LOWER(HEX(r.role_host))) > UNHEX('%s')
      AND NOT EXISTS (SELECT 1 FROM selected a WHERE BINARY a.account_user=r.role_user AND BINARY a.account_host=r.role_host)
    ORDER BY BINARY cursor_key LIMIT %d
)
SELECT /*+ MAX_EXECUTION_TIME(4000) */ JSON_OBJECT(
    'server_uuid',@@GLOBAL.server_uuid,
    'same_configuration',IF(BINARY @@GLOBAL.mandatory_roles=UNHEX('%s'),CAST('true' AS JSON),CAST('false' AS JSON)),
    'activate_all_on_login',IF(@@GLOBAL.activate_all_roles_on_login,CAST('true' AS JSON),CAST('false' AS JSON)),
    'mandatory_roles_configured',IF(LENGTH(TRIM(@@GLOBAL.mandatory_roles))>0,CAST('true' AS JSON),CAST('false' AS JSON)),
    'direct',(
        SELECT JSON_OBJECT('user',a.account_user,'host',a.account_host,'privileges',CONCAT_WS(',',%s),
            'grant_option',IF(d.Grant_priv='Y',CAST('true' AS JSON),CAST('false' AS JSON)))
        FROM selected a CROSS JOIN schema_key s LEFT JOIN mysql.db d
          ON BINARY d.Db=BINARY s.db AND BINARY d.User=BINARY a.account_user AND BINARY LOWER(d.Host)=BINARY a.account_host
    ),
    'roles',COALESCE((SELECT JSON_ARRAYAGG(JSON_OBJECT(
        'user',role_user,'host',role_host,'privileges',privileges,
        'grant_option',IF(grant_option='Y',CAST('true' AS JSON),CAST('false' AS JSON)),
        'direct_membership',IF(direct_membership,CAST('true' AS JSON),CAST('false' AS JSON)),
        'mandatory',IF(mandatory,CAST('true' AS JSON),CAST('false' AS JSON)),
        'via_mandatory',IF(via_mandatory,CAST('true' AS JSON),CAST('false' AS JSON)),
        'active_on_login',IF(active_on_login,CAST('true' AS JSON),CAST('false' AS JSON))
    )) FROM sample),JSON_ARRAY())
)
`, privileges, after, databaseCatalogPageSize+1, configuration, privileges)
}
