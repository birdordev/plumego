SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_inventory_scopes
    ADD COLUMN tracked_completed_at timestamptz,
    ADD COLUMN previous_tracked_completed_at timestamptz;

CREATE FUNCTION cmp_capture_inventory_repeat_completion() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.previous_tracked_completed_at := CASE
        WHEN OLD.completed_credential_revision=NEW.completed_credential_revision
            AND OLD.tracked_completed_at=OLD.completed_at
            AND OLD.tracked_completed_at<NEW.completed_at
        THEN OLD.tracked_completed_at END;
    NEW.tracked_completed_at := NEW.completed_at;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_inventory_repeat_completion BEFORE UPDATE OF completed_at ON cmp_inventory_scopes
    FOR EACH ROW WHEN (
        OLD.running AND NOT NEW.running AND NEW.cursor='' AND
        NEW.completed_at IS NOT NULL AND NEW.completed_at IS DISTINCT FROM OLD.completed_at AND
        NEW.completed_credential_revision=NEW.credential_revision
    ) EXECUTE FUNCTION cmp_capture_inventory_repeat_completion();
