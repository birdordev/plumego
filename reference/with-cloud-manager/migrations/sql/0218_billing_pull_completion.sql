ALTER TABLE cmp_billing_pull_batches
ADD COLUMN completion_key text,
ADD COLUMN completion_etag text,
ADD COLUMN completion_sha256 text,
ADD COLUMN completion_raw bytea,
ADD CONSTRAINT cmp_billing_pull_complete_evidence CHECK (
    (completion_key IS NULL AND completion_etag IS NULL AND completion_sha256 IS NULL AND completion_raw IS NULL)
    OR
    (completion_key IS NOT NULL AND completion_etag IS NOT NULL AND completion_sha256 IS NOT NULL AND completion_raw IS NOT NULL
        AND octet_length(completion_key) BETWEEN 1 AND 1024
        AND completion_etag <> ''
        AND completion_sha256 ~ '^[0-9a-f]{64}$'
        AND octet_length(completion_raw) BETWEEN 1 AND 65536)
);
