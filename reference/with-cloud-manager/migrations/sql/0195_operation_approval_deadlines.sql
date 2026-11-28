SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_instance_operation_budgets
    ADD COLUMN approval_timeout_seconds integer NOT NULL DEFAULT 0;

ALTER TABLE cmp_instance_operation_budgets
    ADD CONSTRAINT cmp_operation_approval_timeout_check
    CHECK (approval_timeout_seconds=0 OR approval_timeout_seconds BETWEEN 60 AND 604800) NOT VALID;

CREATE TABLE cmp_operation_approval_deadlines (
    operation_id text PRIMARY KEY,
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    expires_at timestamptz NOT NULL,
    pending boolean NOT NULL DEFAULT true,
    FOREIGN KEY (tenant_id,project_id,operation_id)
        REFERENCES cmp_instance_operations (tenant_id,project_id,operation_id) ON DELETE CASCADE
);
CREATE INDEX cmp_operation_approval_deadlines_due ON cmp_operation_approval_deadlines
    (tenant_id,project_id,expires_at,operation_id) WHERE pending;

CREATE FUNCTION cmp_capture_operation_approval_deadline() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='INSERT' THEN
        IF NEW.status='awaiting_approval' THEN
            INSERT INTO cmp_operation_approval_deadlines (operation_id,tenant_id,project_id,expires_at)
            SELECT NEW.operation_id,NEW.tenant_id,NEW.project_id,
                NEW.created_at+make_interval(secs=>b.approval_timeout_seconds)
            FROM cmp_instance_operation_budgets AS b
            WHERE (b.tenant_id,b.project_id)=(NEW.tenant_id,NEW.project_id) AND b.approval_timeout_seconds>0;
        END IF;
    ELSIF OLD.status='awaiting_approval' AND NEW.status<>'awaiting_approval' THEN
        UPDATE cmp_operation_approval_deadlines SET pending=false WHERE operation_id=NEW.operation_id;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_operation_approval_deadline_capture AFTER INSERT OR UPDATE OF status ON cmp_instance_operations
    FOR EACH ROW EXECUTE FUNCTION cmp_capture_operation_approval_deadline();

CREATE FUNCTION cmp_guard_operation_approval_deadline() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM cmp_operation_approval_deadlines
        WHERE operation_id=OLD.operation_id AND expires_at<=clock_timestamp()) THEN
        RAISE EXCEPTION 'operation approval deadline expired' USING ERRCODE='PT410';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_operation_approval_deadline_guard BEFORE UPDATE OF status ON cmp_instance_operations
    FOR EACH ROW WHEN (
        OLD.status='awaiting_approval' AND NEW.status NOT IN ('awaiting_approval','failed')
    )
    EXECUTE FUNCTION cmp_guard_operation_approval_deadline();
