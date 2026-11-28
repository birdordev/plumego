CREATE TABLE cmp_tenant_organizations (
    tenant_id text NOT NULL REFERENCES cmp_tenants,
    organization_id text NOT NULL,
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 128),
    parent_id text,
    active boolean NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    PRIMARY KEY (tenant_id,organization_id),
    FOREIGN KEY (tenant_id,parent_id) REFERENCES cmp_tenant_organizations,
    CHECK (parent_id IS DISTINCT FROM organization_id)
);

CREATE INDEX cmp_tenant_organizations_active_children
    ON cmp_tenant_organizations (tenant_id,parent_id) WHERE active;

CREATE TABLE cmp_project_organizations (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    organization_id text,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    PRIMARY KEY (tenant_id,project_id),
    FOREIGN KEY (tenant_id,project_id) REFERENCES cmp_projects,
    FOREIGN KEY (tenant_id,organization_id) REFERENCES cmp_tenant_organizations
);

CREATE INDEX cmp_project_organizations_assignment
    ON cmp_project_organizations (tenant_id,organization_id) WHERE organization_id IS NOT NULL;

ALTER TABLE cmp_tenant_administration_events
    DROP CONSTRAINT cmp_tenant_administration_events_action_check,
    ADD COLUMN organization_id text,
    ADD COLUMN organization_parent text,
    ADD COLUMN organization_name text,
    ADD CONSTRAINT cmp_tenant_administration_events_action_check CHECK (action IN
        ('set-tenant-administrator','create-project','set-organization','assign-project-organization')),
    ADD CONSTRAINT cmp_tenant_administration_events_organization_check CHECK (
        (action <> 'set-organization' OR (actor_id IS NOT NULL AND active IS NOT NULL
            AND organization_id IS NOT NULL AND organization_name IS NOT NULL))
        AND (action <> 'assign-project-organization' OR (actor_id IS NOT NULL AND active IS NULL))
    );
