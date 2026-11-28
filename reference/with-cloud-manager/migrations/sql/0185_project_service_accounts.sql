SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_project_service_accounts (
    tenant_id text NOT NULL,
    principal_id text NOT NULL,
    project_id text NOT NULL,
    PRIMARY KEY (tenant_id,principal_id),
    UNIQUE (tenant_id,project_id,principal_id),
    FOREIGN KEY (tenant_id,project_id,principal_id) REFERENCES cmp_memberships
);

CREATE TABLE cmp_project_service_credentials (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    principal_id text NOT NULL,
    credential_id uuid NOT NULL DEFAULT gen_random_uuid(),
    token_hash bytea NOT NULL UNIQUE REFERENCES cmp_service_tokens,
    ttl_seconds integer NOT NULL CHECK (ttl_seconds BETWEEN 60 AND 7776000),
    replaces uuid,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (tenant_id,project_id,principal_id,credential_id),
    FOREIGN KEY (tenant_id,project_id,principal_id)
        REFERENCES cmp_project_service_accounts (tenant_id,project_id,principal_id),
    FOREIGN KEY (tenant_id,project_id,principal_id,replaces)
        REFERENCES cmp_project_service_credentials (tenant_id,project_id,principal_id,credential_id)
);

CREATE FUNCTION cmp_guard_service_account_project() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    -- Confirm the principal is visible in the current transaction before checking the binding, so concurrent creation cannot bypass the project restriction.
    PERFORM 1 FROM cmp_principals WHERE (tenant_id,principal_id)=(NEW.tenant_id,NEW.principal_id);
    IF NOT FOUND THEN
        RAISE foreign_key_violation USING MESSAGE = 'project principal does not exist';
    END IF;
    IF EXISTS (SELECT 1 FROM cmp_project_service_accounts
        WHERE (tenant_id,principal_id)=(NEW.tenant_id,NEW.principal_id) AND project_id<>NEW.project_id) THEN
        RAISE check_violation USING MESSAGE = 'service account belongs to a different project';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_guard_service_account_project
    BEFORE INSERT OR UPDATE OF tenant_id,principal_id,project_id ON cmp_memberships
    FOR EACH ROW EXECUTE FUNCTION cmp_guard_service_account_project();
