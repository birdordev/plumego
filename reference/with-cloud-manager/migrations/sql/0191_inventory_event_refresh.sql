ALTER TABLE cmp_inventory_schedules
    ADD COLUMN event_refresh_pending boolean NOT NULL DEFAULT false;

CREATE TABLE cmp_inventory_event_sources (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    account_id text NOT NULL,
    principal_id text NOT NULL,
    active boolean NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    PRIMARY KEY (tenant_id,project_id,account_id,principal_id),
    FOREIGN KEY (tenant_id,project_id) REFERENCES cmp_projects,
    FOREIGN KEY (tenant_id,account_id) REFERENCES cmp_cloud_accounts,
    FOREIGN KEY (tenant_id,principal_id) REFERENCES cmp_principals
);

CREATE INDEX cmp_inventory_event_sources_account
    ON cmp_inventory_event_sources (tenant_id,account_id,project_id) WHERE active;

CREATE TABLE cmp_inventory_event_receipts (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    account_id text NOT NULL,
    principal_id text NOT NULL,
    event_id text NOT NULL,
    region text NOT NULL,
    kind text NOT NULL,
    schedule_id bigint NOT NULL REFERENCES cmp_inventory_schedules,
    accepted_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    PRIMARY KEY (tenant_id,project_id,account_id,principal_id,event_id),
    FOREIGN KEY (tenant_id,project_id,account_id,principal_id) REFERENCES cmp_inventory_event_sources
);

CREATE INDEX cmp_inventory_event_receipts_expiration ON cmp_inventory_event_receipts (accepted_at);

CREATE FUNCTION cmp_revoke_transferred_inventory_event_sources() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE cmp_inventory_event_sources
    SET active=false, revision=revision+1
    WHERE (tenant_id,account_id,project_id)=(OLD.tenant_id,OLD.account_id,OLD.project_id) AND active;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_inventory_event_source_transfer AFTER UPDATE OF project_id ON cmp_cloud_accounts
    FOR EACH ROW WHEN (OLD.project_id IS DISTINCT FROM NEW.project_id)
    EXECUTE FUNCTION cmp_revoke_transferred_inventory_event_sources();
