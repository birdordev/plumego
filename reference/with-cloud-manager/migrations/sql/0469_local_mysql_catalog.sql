SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_postgres_catalog_reads
    DROP CONSTRAINT cmp_local_postgres_catalog_target,
    ADD CONSTRAINT cmp_local_postgres_catalog_target CHECK (
        (view_kind IN ('databases','roles','memberships','mysql-databases') AND database_oid=0 AND database_name='')
        OR (view_kind IN ('grants','effective') AND database_oid BETWEEN 1 AND 4294967295
            AND octet_length(database_name) BETWEEN 1 AND 256)
    ) NOT VALID;
