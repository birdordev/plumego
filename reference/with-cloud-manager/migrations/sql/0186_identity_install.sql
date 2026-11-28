CREATE TABLE cmp_identity_install_records (
    event_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id text NOT NULL REFERENCES cmp_tenants,
    action text NOT NULL CHECK (action IN ('bootstrap-project','register-human')),
    subject_id text NOT NULL,
    principal_id text NOT NULL,
    binding_hash bytea NOT NULL CHECK (octet_length(binding_hash)=32),
    db_actor text NOT NULL DEFAULT current_user,
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (tenant_id,action,subject_id),
    FOREIGN KEY (tenant_id,principal_id) REFERENCES cmp_principals
);

CREATE INDEX cmp_identity_install_tenant_history
    ON cmp_identity_install_records (tenant_id,event_id);
