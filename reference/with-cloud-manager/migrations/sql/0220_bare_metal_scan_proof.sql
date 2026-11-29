CREATE TABLE cmp_bare_metal_scan_proofs (
    scope_id bigint PRIMARY KEY REFERENCES cmp_inventory_scopes ON DELETE CASCADE,
    generation bigint NOT NULL CHECK (generation>0),
    started_at timestamptz NOT NULL,
    completed_at timestamptz
);

CREATE FUNCTION cmp_capture_bare_metal_scan_proof() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='INSERT' THEN
        IF NEW.running THEN
            INSERT INTO cmp_bare_metal_scan_proofs(scope_id,generation,started_at)
            VALUES (NEW.scope_id,NEW.generation,clock_timestamp());
        END IF;
    ELSIF NEW.running AND NEW.generation<>OLD.generation THEN
        INSERT INTO cmp_bare_metal_scan_proofs(scope_id,generation,started_at)
        VALUES (NEW.scope_id,NEW.generation,clock_timestamp())
        ON CONFLICT (scope_id) DO UPDATE SET
            generation=EXCLUDED.generation,started_at=EXCLUDED.started_at,completed_at=NULL;
    ELSIF OLD.running AND NOT NEW.running AND NEW.generation=OLD.generation
        AND NEW.completed_at IS NOT NULL AND NEW.completed_at IS DISTINCT FROM OLD.completed_at
        AND NEW.completed_credential_revision=NEW.credential_revision THEN
        UPDATE cmp_bare_metal_scan_proofs SET completed_at=NEW.completed_at
        WHERE (scope_id,generation)=(NEW.scope_id,NEW.generation);
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_bare_metal_scan_proof_capture
    AFTER INSERT OR UPDATE OF generation,completed_at ON cmp_inventory_scopes
    FOR EACH ROW WHEN (NEW.kind='bare-metal')
    EXECUTE FUNCTION cmp_capture_bare_metal_scan_proof();
