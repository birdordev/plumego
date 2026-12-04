SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_redfish_event_subscriptions ADD COLUMN dispatch_credential_revision bigint;

UPDATE cmp_redfish_event_subscriptions AS s
SET dispatch_credential_revision=a.credential_revision
FROM cmp_cloud_accounts AS a
WHERE (s.tenant_id,s.account_id)=(a.tenant_id,a.account_id) AND s.status IN ('creating','deleting');

ALTER TABLE cmp_redfish_event_subscriptions ADD CONSTRAINT cmp_redfish_subscription_dispatch_revision
    CHECK ((status IN ('creating','deleting')) = (dispatch_credential_revision IS NOT NULL)
       AND (dispatch_credential_revision IS NULL OR dispatch_credential_revision>0));

CREATE FUNCTION cmp_capture_redfish_subscription_dispatch_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.dispatch_credential_revision := NULL;
    IF NEW.status IN ('creating','deleting') THEN
        SELECT credential_revision INTO STRICT NEW.dispatch_credential_revision
        FROM cmp_cloud_accounts
        WHERE (tenant_id,account_id)=(NEW.tenant_id,NEW.account_id) FOR SHARE;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_redfish_subscription_dispatch_revision_capture
    BEFORE INSERT OR UPDATE OF status ON cmp_redfish_event_subscriptions
    FOR EACH ROW EXECUTE FUNCTION cmp_capture_redfish_subscription_dispatch_revision();

CREATE TABLE cmp_redfish_subscription_recoveries (
    tenant_id text NOT NULL,
    account_id text NOT NULL,
    project_id text NOT NULL,
    subscription_revision bigint NOT NULL CHECK (subscription_revision>0),
    credential_revision bigint NOT NULL CHECK (credential_revision>0),
    from_status text NOT NULL CHECK (from_status IN ('creating','deleting')),
    evidence_sha256 text NOT NULL CHECK (evidence_sha256 ~ '^[0-9a-f]{64}$'),
    requested_by text NOT NULL,
    requested_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    reviewed_by text,
    reviewed_at timestamptz,
    PRIMARY KEY (tenant_id,account_id,subscription_revision),
    FOREIGN KEY (tenant_id,account_id) REFERENCES cmp_redfish_event_subscriptions,
    FOREIGN KEY (tenant_id,project_id) REFERENCES cmp_projects,
    FOREIGN KEY (tenant_id,requested_by) REFERENCES cmp_principals,
    FOREIGN KEY (tenant_id,reviewed_by) REFERENCES cmp_principals,
    CHECK ((reviewed_by IS NULL) = (reviewed_at IS NULL) AND requested_by IS DISTINCT FROM reviewed_by)
);
