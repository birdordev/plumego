package localruntime

import "fmt"

func mysqlRoleCatalogSQL(user, host, database, after string) string {
	privileges := mysqlPrivilegeProjection("d.")
	return fmt.Sprintf(`
WITH RECURSIVE selected AS (
    SELECT User AS account_user, LOWER(Host) AS account_host
    FROM mysql.user WHERE BINARY User=UNHEX('%s') AND BINARY LOWER(Host)=UNHEX('%s')
), schema_key AS (
    SELECT IF(@@GLOBAL.partial_revokes, name, REPLACE(name,'_',CONCAT(CHAR(92),'_'))) AS db
    FROM (SELECT CONVERT(UNHEX('%s') USING utf8mb4) AS name) AS requested_schema
), direct_edges AS (
    SELECT e.FROM_USER AS role_user, LOWER(e.FROM_HOST) AS role_host,
        IF(@@GLOBAL.activate_all_roles_on_login OR EXISTS (
            SELECT 1 FROM mysql.default_roles dr
            WHERE BINARY dr.USER=BINARY a.account_user AND BINARY LOWER(dr.HOST)=BINARY a.account_host
              AND BINARY dr.DEFAULT_ROLE_USER=BINARY e.FROM_USER
              AND BINARY LOWER(dr.DEFAULT_ROLE_HOST)=BINARY LOWER(e.FROM_HOST)
        ),1,0) AS active_on_login
    FROM mysql.role_edges e JOIN selected a
      ON BINARY e.TO_USER=BINARY a.account_user AND BINARY LOWER(e.TO_HOST)=BINARY a.account_host
), reachable(role_user,role_host,active_on_login) AS (
    SELECT role_user,role_host,active_on_login FROM direct_edges
    UNION DISTINCT
    SELECT e.FROM_USER,LOWER(e.FROM_HOST),r.active_on_login
    FROM reachable r JOIN mysql.role_edges e
      ON BINARY e.TO_USER=BINARY r.role_user AND BINARY LOWER(e.TO_HOST)=BINARY r.role_host
), collapsed AS (
    SELECT BINARY role_user AS role_user,BINARY role_host AS role_host,MAX(active_on_login) AS active_on_login
    FROM reachable GROUP BY BINARY role_user,BINARY role_host
), sample AS (
    SELECT CONVERT(r.role_user USING utf8mb4) AS role_user, CONVERT(r.role_host USING utf8mb4) AS role_host,
        r.active_on_login,
        EXISTS (SELECT 1 FROM direct_edges e WHERE BINARY e.role_user=r.role_user AND BINARY e.role_host=r.role_host) AS direct_membership,
        CONCAT_WS(',',%s) AS privileges, COALESCE(d.Grant_priv,'N') AS grant_option,
        CONCAT(LOWER(HEX(r.role_user)),'/',LOWER(HEX(r.role_host))) AS cursor_key
    FROM collapsed r CROSS JOIN schema_key s LEFT JOIN mysql.db d
      ON BINARY d.Db=BINARY s.db AND BINARY d.User=r.role_user AND BINARY LOWER(d.Host)=r.role_host
    WHERE BINARY CONCAT(LOWER(HEX(r.role_user)),'/',LOWER(HEX(r.role_host))) > UNHEX('%s')
    ORDER BY BINARY cursor_key LIMIT %d
)
SELECT /*+ MAX_EXECUTION_TIME(4000) */ JSON_OBJECT(
    'server_uuid',@@GLOBAL.server_uuid,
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
        'active_on_login',IF(active_on_login,CAST('true' AS JSON),CAST('false' AS JSON))
    )) FROM sample),JSON_ARRAY())
)
`, user, host, database, privileges, after, databaseCatalogPageSize+1, privileges)
}
