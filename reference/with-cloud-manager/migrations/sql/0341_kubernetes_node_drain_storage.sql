ALTER TABLE cmp_node_drain_steps
    ADD COLUMN storage_fingerprint text NOT NULL DEFAULT '',
    ADD CONSTRAINT cmp_node_drain_storage_fingerprint
        CHECK (storage_fingerprint = '' OR storage_fingerprint ~ '^[0-9a-f]{64}$');

CREATE FUNCTION cmp_check_node_drain_storage_dispatch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.storage_fingerprint IS DISTINCT FROM OLD.storage_fingerprint THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='node drain storage fingerprint is immutable';
    END IF;
    IF NEW.phase='armed' AND OLD.phase<>'armed'
        AND current_setting('cmp.node_drain_storage_guard',true)
            IS DISTINCT FROM COALESCE(NULLIF(NEW.storage_fingerprint,''),'-') THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='node drain arming requires storage-aware worker';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_node_drain_storage_dispatch
    BEFORE UPDATE OF phase,storage_fingerprint ON cmp_node_drain_steps FOR EACH ROW
    EXECUTE FUNCTION cmp_check_node_drain_storage_dispatch();
