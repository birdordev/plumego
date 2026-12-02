CREATE TABLE cmp_kvm_placement_groups (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    site_id text NOT NULL,
    group_id text NOT NULL CHECK (group_id ~ '^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$'),
    policy text NOT NULL CHECK (policy IN ('affinity','anti-affinity')),
    PRIMARY KEY (tenant_id,project_id,site_id,group_id),
    UNIQUE (tenant_id,project_id,site_id,group_id,policy),
    FOREIGN KEY (tenant_id,project_id) REFERENCES cmp_projects
);

ALTER TABLE cmp_kvm_placements
    ADD COLUMN placement_group_id text,
    ADD COLUMN placement_group_policy text,
    ADD CHECK ((placement_group_id IS NULL)=(placement_group_policy IS NULL)),
    ADD FOREIGN KEY (tenant_id,project_id,site_id,placement_group_id,placement_group_policy)
        REFERENCES cmp_kvm_placement_groups (tenant_id,project_id,site_id,group_id,policy);

CREATE INDEX cmp_kvm_placement_group_members ON cmp_kvm_placements
    (tenant_id,project_id,site_id,placement_group_id)
    WHERE placement_group_id IS NOT NULL AND released_at IS NULL AND expired_at IS NULL;
