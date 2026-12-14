SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_local_website_gateway_rule_counts (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    site_id text NOT NULL,
    daily boolean NOT NULL,
    at timestamptz NOT NULL,
    rule text NOT NULL CHECK (rule ~ '^(gateway|site)/[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    blocks bigint NOT NULL CHECK (blocks > 0),
    PRIMARY KEY (tenant_id,project_id,connector_id,site_id,daily,at,rule),
    FOREIGN KEY (tenant_id,project_id,connector_id,site_id)
        REFERENCES cmp_local_website_traffic_sources (tenant_id,project_id,connector_id,site_id) ON DELETE CASCADE
);

CREATE INDEX cmp_website_gateway_rules_expiration ON cmp_local_website_gateway_rule_counts
    (tenant_id,project_id,daily,at);
