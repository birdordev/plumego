SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_asset_remote_project_bindings (
    tenant_id text NOT NULL,
    account_id text NOT NULL,
    remote_project text NOT NULL CHECK (octet_length(remote_project) BETWEEN 1 AND 128),
    project_id text NOT NULL,
    PRIMARY KEY (tenant_id,account_id,remote_project),
    FOREIGN KEY (tenant_id,account_id) REFERENCES cmp_cloud_accounts,
    FOREIGN KEY (tenant_id,project_id) REFERENCES cmp_projects
);

CREATE TRIGGER cmp_asset_remote_project_bindings_revision AFTER INSERT OR UPDATE OR DELETE ON cmp_asset_remote_project_bindings
    FOR EACH ROW EXECUTE FUNCTION cmp_track_asset_tag_rule_set();

ALTER TABLE cmp_asset_tag_assignments
    ADD COLUMN assignment_source text NOT NULL DEFAULT 'tag_rule',
    ADD COLUMN remote_project text,
    ADD CONSTRAINT cmp_asset_assignment_source CHECK (assignment_source IN ('tag_rule','remote_project')) NOT VALID,
    ADD CONSTRAINT cmp_asset_assignment_remote_project CHECK (
        (remote_project IS NOT NULL)=(assignment_source='remote_project' AND state='mapped')
    ) NOT VALID;

ALTER TABLE cmp_instance_desired_power
    DROP CONSTRAINT cmp_instance_desired_power_ownership_source_check,
    ADD CONSTRAINT cmp_instance_desired_power_ownership_source_check
        CHECK (ownership_source IN ('account','manual','tag_rule','remote_project')) NOT VALID;
