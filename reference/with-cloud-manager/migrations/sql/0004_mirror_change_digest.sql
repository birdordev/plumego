SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_cmdb_reconciliations ADD COLUMN changes_sha256 text
    CHECK (changes_sha256 ~ '^[a-f0-9]{64}$');
