SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_alibaba_cache_backup_checkpoints (
    operation_id text NOT NULL REFERENCES cmp_cache_backup_intents ON DELETE CASCADE,
    job_id text NOT NULL CHECK (job_id ~ '^[1-9][0-9]{0,19}$'),
    request_id text NOT NULL CHECK (request_id ~ '^[A-Za-z0-9_.:-]{1,128}$'),
    credential_revision bigint NOT NULL CHECK (credential_revision > 0),
    observed_at timestamptz NOT NULL,
    files jsonb NOT NULL CHECK (jsonb_typeof(files)='array' AND jsonb_array_length(files) BETWEEN 1 AND 5000),
    PRIMARY KEY (operation_id,job_id)
);

CREATE FUNCTION cmp_clear_alibaba_cache_backup_checkpoints() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM cmp_alibaba_cache_backup_checkpoints WHERE operation_id=NEW.operation_id;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_clear_alibaba_cache_backup_checkpoints
    AFTER UPDATE OF status ON cmp_instance_operations
    FOR EACH ROW WHEN (OLD.action='create-cache-backup' AND OLD.status='observing' AND NEW.status<>'observing')
    EXECUTE FUNCTION cmp_clear_alibaba_cache_backup_checkpoints();
