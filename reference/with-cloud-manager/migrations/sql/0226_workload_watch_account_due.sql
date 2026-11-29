CREATE INDEX cmp_inventory_schedule_watch_account_due
    ON cmp_inventory_schedules (tenant_id, account_id, next_at, schedule_id)
    WHERE enabled AND kind = 'kubernetes-workload-watch';
