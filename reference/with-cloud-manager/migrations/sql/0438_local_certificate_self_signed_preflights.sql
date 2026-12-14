SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_connectors ADD COLUMN certificate_self_signed_targets jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(certificate_self_signed_targets)='object');
ALTER TABLE cmp_local_connectors ADD COLUMN certificate_self_signed_targets_at timestamptz;

CREATE TABLE cmp_local_certificate_self_signed_preflights (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    id text NOT NULL,
    requester text NOT NULL,
    requester_revision bigint NOT NULL CHECK (requester_revision>0),
    input jsonb NOT NULL,
    state text NOT NULL CHECK (state IN ('pending','claimed','ready','ineligible','unavailable')),
    expires_at timestamptz NOT NULL,
    lease_hash bytea,
    lease_until timestamptz,
    plan jsonb,
    PRIMARY KEY (tenant_id,project_id,connector_id,id),
    FOREIGN KEY (tenant_id,project_id,connector_id) REFERENCES cmp_local_connectors,
    FOREIGN KEY (tenant_id,requester) REFERENCES cmp_principals,
    CHECK ((lease_hash IS NULL)=(lease_until IS NULL)),
    CHECK ((state='pending')=(lease_hash IS NULL)),
    CHECK ((state='ready')=(plan IS NOT NULL))
);

CREATE INDEX cmp_local_certificate_self_signed_preflights_expiry
    ON cmp_local_certificate_self_signed_preflights(tenant_id,project_id,expires_at);
