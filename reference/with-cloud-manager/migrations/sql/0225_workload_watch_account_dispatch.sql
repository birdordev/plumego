CREATE INDEX cmp_inventory_schedule_watch_account_lease
    ON cmp_inventory_schedules (tenant_id, account_id, lease_until)
    WHERE kind = 'kubernetes-workload-watch' AND lease_until IS NOT NULL;
