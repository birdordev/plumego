SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_inventory_scopes
    ADD COLUMN repeat_scan_started_at timestamptz,
    ADD COLUMN tracked_started_at timestamptz,
    ADD COLUMN previous_tracked_started_at timestamptz,
    ADD CHECK (tracked_started_at IS NULL OR
        (tracked_completed_at IS NOT NULL AND tracked_started_at<=tracked_completed_at)),
    ADD CHECK (previous_tracked_started_at IS NULL OR
        (previous_tracked_completed_at IS NOT NULL AND previous_tracked_started_at<=previous_tracked_completed_at));

DROP TRIGGER cmp_inventory_repeat_completion ON cmp_inventory_scopes;

CREATE OR REPLACE FUNCTION cmp_capture_inventory_repeat_completion() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='INSERT' THEN
        IF NEW.running THEN
            NEW.repeat_scan_started_at := clock_timestamp();
        END IF;
        RETURN NEW;
    END IF;

    IF NEW.running AND NEW.generation<>OLD.generation THEN
        NEW.repeat_scan_started_at := clock_timestamp();
    ELSIF OLD.running AND NOT NEW.running AND NEW.generation=OLD.generation AND NEW.cursor='' AND
        NEW.completed_at IS NOT NULL AND NEW.completed_at IS DISTINCT FROM OLD.completed_at AND
        NEW.completed_credential_revision=NEW.credential_revision THEN
        NEW.previous_tracked_completed_at := CASE
            WHEN OLD.completed_credential_revision=NEW.completed_credential_revision
                AND OLD.tracked_completed_at=OLD.completed_at
                AND OLD.tracked_completed_at<NEW.completed_at
            THEN OLD.tracked_completed_at END;
        NEW.previous_tracked_started_at := CASE
            WHEN NEW.previous_tracked_completed_at IS NOT NULL THEN OLD.tracked_started_at END;
        NEW.tracked_started_at := CASE
            WHEN OLD.repeat_scan_started_at<=NEW.completed_at THEN OLD.repeat_scan_started_at END;
        NEW.tracked_completed_at := NEW.completed_at;
        NEW.repeat_scan_started_at := NULL;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_inventory_repeat_completion
    BEFORE INSERT OR UPDATE OF generation,completed_at ON cmp_inventory_scopes
    FOR EACH ROW EXECUTE FUNCTION cmp_capture_inventory_repeat_completion();
