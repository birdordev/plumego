SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_postgres_catalog_reads
    DROP CONSTRAINT cmp_local_postgres_catalog_target,
    DROP CONSTRAINT cmp_local_database_catalog_after_limit,
    ADD CONSTRAINT cmp_local_postgres_catalog_target CHECK (
        (view_kind IN ('databases','roles','memberships','mysql-databases') AND database_oid=0 AND database_name='')
        OR (view_kind IN ('grants','effective') AND database_oid BETWEEN 1 AND 4294967295
            AND octet_length(database_name) BETWEEN 1 AND 256)
        OR (view_kind IN ('mysql-grants','mysql-role-access','mysql-object-grants') AND database_oid=0 AND database_name ~ '^[a-z][a-z0-9_]{0,63}$')
    ) NOT VALID,
    ADD CONSTRAINT cmp_local_database_catalog_after_limit CHECK (
        octet_length(after_name)<=CASE
            WHEN view_kind='mysql-object-grants' THEN 1800
            WHEN view_kind IN ('mysql-grants','mysql-role-access') THEN 703
            ELSE 256 END
    ) NOT VALID;
