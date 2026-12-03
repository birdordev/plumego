SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_operation_approval_batches (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    reviewer_id text NOT NULL,
    idempotency_key text NOT NULL,
    request_hash bytea NOT NULL CHECK (octet_length(request_hash)=32),
    receipt jsonb NOT NULL CHECK (jsonb_typeof(receipt)='object'),
    PRIMARY KEY (tenant_id,project_id,reviewer_id,idempotency_key),
    FOREIGN KEY (tenant_id,project_id) REFERENCES cmp_projects,
    FOREIGN KEY (tenant_id,reviewer_id) REFERENCES cmp_principals
);
