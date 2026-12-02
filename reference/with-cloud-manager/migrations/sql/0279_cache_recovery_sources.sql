SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_cache_backup_intents ADD COLUMN backup_evidence_valid_until timestamptz;

CREATE INDEX cmp_completed_cache_backup_sources
    ON cmp_instance_operations (tenant_id,project_id,scope_id,external_id,credential_revision,ownership_revision,updated_at DESC,operation_id DESC)
    WHERE action='create-cache-backup' AND status='succeeded' AND outcome_reason='cache_backup_observed';
