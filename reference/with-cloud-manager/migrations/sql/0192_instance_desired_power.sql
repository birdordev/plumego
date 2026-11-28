ALTER TABLE cmp_inventory_objects
    ADD COLUMN power_observation_source text NOT NULL DEFAULT 'inventory_snapshot';

ALTER TABLE cmp_inventory_objects ADD CONSTRAINT cmp_inventory_power_observation_source
    CHECK (power_observation_source IN ('inventory_snapshot','operation_readback')) NOT VALID;

CREATE TABLE cmp_instance_desired_power (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    scope_id bigint NOT NULL,
    external_id text NOT NULL,
    state text NOT NULL CHECK (state IN ('unset','running','stopped')),
    max_age_seconds integer NOT NULL CHECK (max_age_seconds BETWEEN 60 AND 604800),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    ownership_revision bigint NOT NULL CHECK (ownership_revision > 0),
    ownership_source text NOT NULL CHECK (ownership_source IN ('account','manual','tag_rule')),
    modified_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    PRIMARY KEY (tenant_id,project_id,scope_id,external_id),
    FOREIGN KEY (tenant_id,project_id) REFERENCES cmp_projects,
    FOREIGN KEY (tenant_id,scope_id) REFERENCES cmp_inventory_scopes(tenant_id,scope_id),
    FOREIGN KEY (scope_id,external_id) REFERENCES cmp_inventory_objects
);
