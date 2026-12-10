SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_local_website_traffic_sources (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    site_id text NOT NULL,
    format text NOT NULL CHECK (format IN ('nginx','caddy')),
    revision bigint NOT NULL CHECK (revision >= 0),
    cursor jsonb NOT NULL,
    report_hash bytea,
    last_seen_at timestamptz NOT NULL,
    routes text[] NOT NULL DEFAULT '{}' CHECK (cardinality(routes) <= 32),
    gaps bigint NOT NULL DEFAULT 0,
    dropped bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (tenant_id, project_id, connector_id, site_id),
    FOREIGN KEY (tenant_id, project_id, connector_id)
        REFERENCES cmp_local_connectors (tenant_id, project_id, connector_id) ON DELETE CASCADE
);

CREATE TABLE cmp_local_website_traffic_minutes (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    site_id text NOT NULL,
    minute timestamptz NOT NULL,
    route text NOT NULL,
    requests bigint NOT NULL,
    bytes_in bigint NOT NULL,
    bytes_out bigint NOT NULL,
    page_views bigint NOT NULL,
    redirects bigint NOT NULL,
    client_errors bigint NOT NULL,
    server_errors bigint NOT NULL,
    slow_requests bigint NOT NULL,
    latency bigint[] NOT NULL CHECK (cardinality(latency)=9),
    PRIMARY KEY (tenant_id, project_id, connector_id, site_id,minute,route),
    FOREIGN KEY (tenant_id, project_id, connector_id, site_id)
        REFERENCES cmp_local_website_traffic_sources (tenant_id, project_id, connector_id, site_id) ON DELETE CASCADE
);
