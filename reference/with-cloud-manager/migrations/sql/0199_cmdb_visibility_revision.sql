SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_cmdb_visibility_revisions (
    tenant_id text NOT NULL REFERENCES cmp_tenants ON DELETE CASCADE,
    account_id text NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    PRIMARY KEY (tenant_id,account_id)
);

CREATE FUNCTION cmp_cmdb_mark_account_visibility() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO cmp_cmdb_visibility_revisions AS current (tenant_id,account_id)
        SELECT DISTINCT tenant_id,account_id FROM affected ORDER BY tenant_id,account_id
    ON CONFLICT (tenant_id,account_id) DO UPDATE SET revision=current.revision+1;
    RETURN NULL;
END;
$$;

CREATE FUNCTION cmp_cmdb_mark_asset_visibility() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO cmp_cmdb_visibility_revisions AS current (tenant_id,account_id)
        SELECT DISTINCT s.tenant_id,s.account_id FROM affected AS asset
        JOIN cmp_inventory_scopes AS s USING (tenant_id,scope_id)
        ORDER BY s.tenant_id,s.account_id
    ON CONFLICT (tenant_id,account_id) DO UPDATE SET revision=current.revision+1;
    RETURN NULL;
END;
$$;

CREATE TRIGGER cmp_cmdb_account_added AFTER INSERT ON cmp_cloud_accounts
    REFERENCING NEW TABLE AS affected FOR EACH STATEMENT EXECUTE FUNCTION cmp_cmdb_mark_account_visibility();
CREATE TRIGGER cmp_cmdb_account_changed AFTER UPDATE ON cmp_cloud_accounts
    REFERENCING NEW TABLE AS affected FOR EACH STATEMENT EXECUTE FUNCTION cmp_cmdb_mark_account_visibility();
CREATE TRIGGER cmp_cmdb_account_removed AFTER DELETE ON cmp_cloud_accounts
    REFERENCING OLD TABLE AS affected FOR EACH STATEMENT EXECUTE FUNCTION cmp_cmdb_mark_account_visibility();

CREATE TRIGGER cmp_cmdb_share_added AFTER INSERT ON cmp_cloud_account_grants
    REFERENCING NEW TABLE AS affected FOR EACH STATEMENT EXECUTE FUNCTION cmp_cmdb_mark_account_visibility();
CREATE TRIGGER cmp_cmdb_share_changed AFTER UPDATE ON cmp_cloud_account_grants
    REFERENCING NEW TABLE AS affected FOR EACH STATEMENT EXECUTE FUNCTION cmp_cmdb_mark_account_visibility();
CREATE TRIGGER cmp_cmdb_share_removed AFTER DELETE ON cmp_cloud_account_grants
    REFERENCING OLD TABLE AS affected FOR EACH STATEMENT EXECUTE FUNCTION cmp_cmdb_mark_account_visibility();

CREATE TRIGGER cmp_cmdb_owner_added AFTER INSERT ON cmp_asset_ownership
    REFERENCING NEW TABLE AS affected FOR EACH STATEMENT EXECUTE FUNCTION cmp_cmdb_mark_asset_visibility();
CREATE TRIGGER cmp_cmdb_owner_changed AFTER UPDATE ON cmp_asset_ownership
    REFERENCING NEW TABLE AS affected FOR EACH STATEMENT EXECUTE FUNCTION cmp_cmdb_mark_asset_visibility();
CREATE TRIGGER cmp_cmdb_owner_removed AFTER DELETE ON cmp_asset_ownership
    REFERENCING OLD TABLE AS affected FOR EACH STATEMENT EXECUTE FUNCTION cmp_cmdb_mark_asset_visibility();

CREATE TRIGGER cmp_cmdb_tag_assignment_added AFTER INSERT ON cmp_asset_tag_assignments
    REFERENCING NEW TABLE AS affected FOR EACH STATEMENT EXECUTE FUNCTION cmp_cmdb_mark_asset_visibility();
CREATE TRIGGER cmp_cmdb_tag_assignment_changed AFTER UPDATE ON cmp_asset_tag_assignments
    REFERENCING NEW TABLE AS affected FOR EACH STATEMENT EXECUTE FUNCTION cmp_cmdb_mark_asset_visibility();
CREATE TRIGGER cmp_cmdb_tag_assignment_removed AFTER DELETE ON cmp_asset_tag_assignments
    REFERENCING OLD TABLE AS affected FOR EACH STATEMENT EXECUTE FUNCTION cmp_cmdb_mark_asset_visibility();
