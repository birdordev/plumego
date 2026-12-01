LOCK TABLE cmp_asset_management_modes, cmp_instance_power_management, cmp_asset_management_takeovers
    IN ACCESS EXCLUSIVE MODE;

ALTER TABLE cmp_asset_management_takeovers ADD COLUMN applied_revision bigint;

UPDATE cmp_asset_management_takeovers SET applied_revision=mode_revision+1 WHERE status='approved';

ALTER TABLE cmp_asset_management_takeovers ADD CONSTRAINT cmp_takeover_application_revision
    CHECK (applied_revision IS NULL OR (status='approved' AND applied_revision=mode_revision+1));

ALTER TABLE cmp_asset_management_modes ADD COLUMN takeover_request_id text
    REFERENCES cmp_asset_management_takeovers(request_id);

ALTER TABLE cmp_instance_power_management ADD COLUMN takeover_request_id text
    REFERENCES cmp_asset_management_takeovers(request_id);

CREATE FUNCTION cmp_require_management_takeover() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    required boolean;
    requested_coverage text := '';
BEGIN
    IF OLD.mode='platform' THEN
        IF TG_OP='DELETE' THEN
            RETURN OLD;
        END IF;
        RETURN NEW;
    END IF;

    IF TG_OP='DELETE' THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='cmp_enforce_management_takeover',
            MESSAGE='restricted management policy cannot be removed';
    END IF;
    IF (NEW.scope_id,NEW.external_id) IS DISTINCT FROM (OLD.scope_id,OLD.external_id) THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='cmp_enforce_management_takeover',
            MESSAGE='restricted management policy cannot be moved';
    END IF;

    required := NEW.mode='platform';
    IF TG_ARGV[0]='instance' THEN
        requested_coverage := NEW.coverage;
        required := required OR (OLD.coverage='lifecycle' AND NEW.coverage='power');
    END IF;
    IF NOT required THEN
        RETURN NEW;
    END IF;

    IF NEW.revision=OLD.revision+1 AND NEW.takeover_request_id IS DISTINCT FROM OLD.takeover_request_id THEN
        UPDATE cmp_asset_management_takeovers SET applied_revision=NEW.revision
        WHERE request_id=NEW.takeover_request_id AND (scope_id,external_id)=(OLD.scope_id,OLD.external_id)
          AND mode_revision=OLD.revision AND (mode,coverage)=(NEW.mode,requested_coverage)
          AND status='approved' AND applied_revision IS NULL;
        IF FOUND THEN
            RETURN NEW;
        END IF;
    END IF;

    RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='cmp_enforce_management_takeover',
        MESSAGE='management write authority requires an unused takeover decision';
END $$;

CREATE TRIGGER cmp_enforce_management_takeover BEFORE UPDATE OR DELETE ON cmp_asset_management_modes
    FOR EACH ROW EXECUTE FUNCTION cmp_require_management_takeover('asset');

CREATE TRIGGER cmp_enforce_management_takeover BEFORE UPDATE OR DELETE ON cmp_instance_power_management
    FOR EACH ROW EXECUTE FUNCTION cmp_require_management_takeover('instance');
