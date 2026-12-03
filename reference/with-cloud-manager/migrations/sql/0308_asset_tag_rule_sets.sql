SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_asset_tag_rule_sets (
    tenant_id text NOT NULL,
    account_id text NOT NULL,
    revision bigint NOT NULL CHECK (revision>0),
    PRIMARY KEY (tenant_id,account_id),
    FOREIGN KEY (tenant_id,account_id) REFERENCES cmp_cloud_accounts ON DELETE CASCADE
);

INSERT INTO cmp_asset_tag_rule_sets (tenant_id,account_id,revision)
SELECT DISTINCT tenant_id,account_id,1 FROM cmp_asset_tag_rules;

CREATE FUNCTION cmp_bump_asset_tag_rule_set(tag_tenant text, tag_account text) RETURNS void LANGUAGE sql AS $$
    INSERT INTO cmp_asset_tag_rule_sets AS s (tenant_id,account_id,revision)
    VALUES (tag_tenant,tag_account,1)
    ON CONFLICT (tenant_id,account_id) DO UPDATE SET revision=s.revision+1;
$$;

CREATE FUNCTION cmp_track_asset_tag_rule_set() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='UPDATE' AND NEW IS NOT DISTINCT FROM OLD THEN
        RETURN NULL;
    END IF;
    IF TG_OP='DELETE' OR (TG_OP='UPDATE' AND (OLD.tenant_id,OLD.account_id) IS DISTINCT FROM (NEW.tenant_id,NEW.account_id)) THEN
        PERFORM cmp_bump_asset_tag_rule_set(OLD.tenant_id,OLD.account_id);
    END IF;
    IF TG_OP<>'DELETE' THEN
        PERFORM cmp_bump_asset_tag_rule_set(NEW.tenant_id,NEW.account_id);
    END IF;
    RETURN NULL;
END;
$$;

CREATE TRIGGER cmp_asset_tag_rules_revision AFTER INSERT OR UPDATE OR DELETE ON cmp_asset_tag_rules
    FOR EACH ROW EXECUTE FUNCTION cmp_track_asset_tag_rule_set();
