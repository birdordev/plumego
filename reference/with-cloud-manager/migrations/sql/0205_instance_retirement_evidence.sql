SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_instance_retirement_intents
    ADD COLUMN last_scoped_status_attempt integer NOT NULL DEFAULT 0 CHECK (last_scoped_status_attempt>=0);

CREATE FUNCTION cmp_clear_stale_retirement_status_attempt() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.last_absence_attempt=0 OR (NEW.last_absence_attempt<>OLD.last_absence_attempt
        AND NEW.last_scoped_status_attempt=OLD.last_scoped_status_attempt) THEN
        NEW.last_scoped_status_attempt := 0;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_instance_retirement_status_attempt
    BEFORE UPDATE OF last_absence_attempt ON cmp_instance_retirement_intents FOR EACH ROW
    EXECUTE FUNCTION cmp_clear_stale_retirement_status_attempt();

CREATE FUNCTION cmp_require_retirement_status_evidence() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT FROM cmp_cloud_accounts WHERE (tenant_id,account_id)=(NEW.tenant_id,NEW.account_id) AND provider='alibaba-ecs')
        AND NOT EXISTS (SELECT FROM cmp_instance_retirement_intents WHERE operation_id=NEW.operation_id
            AND absence_observations=2 AND last_scoped_status_attempt>0 AND last_scoped_status_attempt=last_absence_attempt) THEN
        RETURN NULL;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_instance_retirement_status_evidence
    BEFORE UPDATE OF status ON cmp_instance_operations FOR EACH ROW
    WHEN (NEW.action='retire-instance' AND NEW.status='succeeded' AND OLD.status IS DISTINCT FROM NEW.status)
    EXECUTE FUNCTION cmp_require_retirement_status_evidence();
