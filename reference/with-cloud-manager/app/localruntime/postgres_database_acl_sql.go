package localruntime

const postgresDatabaseACLStateSQL = `
WITH states AS (
    SELECT t.database,t.role,t.privilege,d.oid::bigint AS database_oid,d.datdba::bigint AS owner_oid,
           r.oid::bigint AS role_oid,a.oid::bigint AS grantor_oid,
           edge.grantor IS NOT NULL AS own_edge,COALESCE(edge.is_grantable,false) AS own_grant_option
    FROM pg_catalog.json_to_recordset(:'targets'::json) AS t(database text, role text, privilege text)
    JOIN pg_catalog.pg_database d ON d.datname::text=t.database AND NOT d.datistemplate
    JOIN pg_catalog.pg_roles r ON r.rolname::text=t.role
    JOIN pg_catalog.pg_roles a ON a.rolname=current_user
    LEFT JOIN LATERAL pg_catalog.aclexplode(d.datacl) edge
      ON edge.grantor=a.oid AND edge.grantee=r.oid AND edge.privilege_type=t.privilege
    WHERE NOT a.rolsuper AND a.oid NOT IN (r.oid,d.datdba) AND r.oid<>d.datdba
      AND NOT r.rolsuper AND NOT r.rolcreaterole AND NOT r.rolcreatedb AND NOT r.rolreplication AND NOT r.rolbypassrls
      AND pg_catalog.current_setting('fsync')='on'
      AND EXISTS (SELECT FROM pg_catalog.aclexplode(d.datacl) permission
          WHERE permission.grantee=a.oid AND permission.privilege_type=t.privilege AND permission.is_grantable)
      AND EXISTS (SELECT FROM pg_catalog.pg_class c
          WHERE c.oid=pg_catalog.to_regclass('plumego_database_ops.acl_receipts')
            AND c.relkind='r' AND c.relpersistence='p')
)
`

const postgresDatabaseACLCatalogSQL = postgresDatabaseACLStateSQL + `
SELECT pg_catalog.json_build_object('system_identifier',ctl.system_identifier::text,'states',COALESCE((
    SELECT pg_catalog.json_agg(states ORDER BY database COLLATE "C",role COLLATE "C",privilege COLLATE "C") FROM states
),'[]'::json))
FROM pg_catalog.pg_control_system() ctl
WHERE pg_catalog.current_setting('server_version_num')::int>=160000 AND NOT pg_catalog.pg_is_in_recovery()
  AND pg_catalog.has_schema_privilege(current_user,'plumego_database_ops','USAGE')
  AND pg_catalog.has_table_privilege(current_user,'plumego_database_ops.acl_receipts','SELECT')
  AND pg_catalog.has_table_privilege(current_user,'plumego_database_ops.acl_receipts','INSERT')
`

const postgresDatabaseACLEligibleSQL = `
SELECT FROM states s CROSS JOIN pg_catalog.pg_control_system() ctl
WHERE ctl.system_identifier::text=:'system_id' AND NOT pg_catalog.pg_is_in_recovery()
  AND (s.database_oid,s.owner_oid,s.role_oid,s.grantor_oid)=(:'database_oid'::bigint,:'owner_oid'::bigint,:'role_oid'::bigint,:'grantor_oid'::bigint)
  AND NOT s.own_grant_option
`

const postgresMutateDatabaseACLSQL = postgresWriteTransactionSQL + `
SELECT pg_catalog.pg_advisory_xact_lock(pg_catalog.hashtextextended('plumego-database-acl:'||:'database_oid',0));
` + postgresDatabaseACLStateSQL + `
SELECT EXISTS (` + postgresDatabaseACLEligibleSQL + `
  AND s.own_edge<>:'is_grant'::boolean
  AND NOT EXISTS (SELECT FROM plumego_database_ops.acl_receipts WHERE operation_key=:'operation_key')
) AS eligible \gset
\if :eligible
\if :is_grant
GRANT :privilege ON DATABASE :"database" TO :"role" GRANTED BY CURRENT_USER;
\else
REVOKE :privilege ON DATABASE :"database" FROM :"role" GRANTED BY CURRENT_USER RESTRICT;
\endif
` + postgresDatabaseACLStateSQL + `
SELECT EXISTS (` + postgresDatabaseACLEligibleSQL + ` AND s.own_edge=:'is_grant'::boolean) AS verified \gset
\if :verified
INSERT INTO plumego_database_ops.acl_receipts(operation_key) VALUES (:'operation_key');
COMMIT;
SELECT 'committed';
\else
ROLLBACK;
SELECT 'not_sent';
\endif
\else
ROLLBACK;
SELECT 'not_sent';
\endif
`

const postgresDatabaseACLReadbackSQL = postgresDatabaseACLStateSQL + `
SELECT pg_catalog.json_build_object('verified', EXISTS (` + postgresDatabaseACLEligibleSQL + `
  AND s.own_edge=:'is_grant'::boolean
  AND EXISTS (SELECT FROM plumego_database_ops.acl_receipts WHERE operation_key=:'operation_key')
))
`
