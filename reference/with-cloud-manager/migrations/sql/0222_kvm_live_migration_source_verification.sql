ALTER TABLE cmp_kvm_live_migrations
    ADD COLUMN prepared_source_uuid uuid,
    ADD COLUMN verified_source_uuid uuid,
    ADD CHECK (prepared_source_uuid IS NULL OR prepared_at IS NOT NULL),
    ADD CHECK (verified_source_uuid IS NULL OR status='completed');
