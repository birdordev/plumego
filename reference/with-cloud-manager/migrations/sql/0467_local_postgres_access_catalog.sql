SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_postgres_catalog_reads
    ADD COLUMN view_kind text NOT NULL DEFAULT 'databases',
    ADD COLUMN database_oid bigint NOT NULL DEFAULT 0,
    ADD COLUMN database_name text NOT NULL DEFAULT '',
    ADD CONSTRAINT cmp_local_postgres_catalog_target CHECK (
        (view_kind IN ('databases','roles') AND database_oid=0 AND database_name='')
        OR (view_kind='grants' AND database_oid BETWEEN 1 AND 4294967295
            AND octet_length(database_name) BETWEEN 1 AND 256)
    );
