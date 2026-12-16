SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_project_alerts DROP CONSTRAINT cmp_project_alert_protection_schedule_scope,
    ADD CONSTRAINT cmp_project_alert_protection_schedule_scope CHECK (
        CASE WHEN rule='local_protection_schedule_unhealthy' THEN
            asset_id IS NULL AND resource_kind='protection-schedule' AND account_id='' AND region=''
            AND subject_id ~ '^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}/[a-z0-9](?:[a-z0-9-]{0,43}[a-z0-9])?$'
            AND source_status IN ('capture_failed','remote_failed','overdue','interrupted','snapshot_count','snapshot_bytes')
            AND (protection_attempt_floor IS NOT NULL OR protection_slot_floor IS NOT NULL)
        ELSE protection_attempt_floor IS NULL AND protection_slot_floor IS NULL END
    ) NOT VALID;
