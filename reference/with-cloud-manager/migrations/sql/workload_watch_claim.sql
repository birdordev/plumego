-- Prefer the globally earliest-due schedule first. $1 is the per-account lease cap minus one.
WITH first_due AS MATERIALIZED (
    SELECT s.schedule_id
    FROM cmp_inventory_schedules AS s
    WHERE s.kind = 'kubernetes-workload-watch' AND s.enabled
      AND s.next_at <= statement_timestamp()
      AND (s.lease_until IS NULL OR s.lease_until <= statement_timestamp())
    ORDER BY s.next_at, s.schedule_id LIMIT 1
), first_locked AS MATERIALIZED (
    SELECT s.schedule_id
    FROM first_due
    JOIN cmp_inventory_schedules AS s USING (schedule_id)
    JOIN cmp_cloud_accounts AS a USING (tenant_id, account_id)
    WHERE a.mode IN ('read_only', 'write_enabled')
      AND NOT EXISTS (
          SELECT 1
          FROM cmp_inventory_schedules AS active
          WHERE (active.tenant_id, active.account_id) = (a.tenant_id, a.account_id)
            AND active.kind = 'kubernetes-workload-watch' AND active.lease_until > statement_timestamp()
          OFFSET $1
      )
    FOR NO KEY UPDATE OF a, s SKIP LOCKED
), available AS MATERIALIZED (
    -- Exclude saturated accounts before considering more due schedules.
    SELECT a.tenant_id, a.account_id
    FROM cmp_cloud_accounts AS a
    WHERE EXISTS (SELECT 1 FROM first_due) AND NOT EXISTS (SELECT 1 FROM first_locked)
      AND a.mode IN ('read_only', 'write_enabled')
      AND NOT EXISTS (
          SELECT 1
          FROM cmp_inventory_schedules AS active
          WHERE (active.tenant_id, active.account_id) = (a.tenant_id, a.account_id)
            AND active.kind = 'kubernetes-workload-watch' AND active.lease_until > statement_timestamp()
          OFFSET $1
      )
), next_locked AS (
    -- Let each eligible account contribute its first lockable schedule to the global order.
    SELECT head.schedule_id
    FROM available
    CROSS JOIN LATERAL (
        SELECT s.schedule_id, s.next_at
        FROM cmp_inventory_schedules AS s
        WHERE (s.tenant_id, s.account_id) = (available.tenant_id, available.account_id)
          AND s.kind = 'kubernetes-workload-watch' AND s.enabled
          AND s.next_at <= statement_timestamp()
          AND (s.lease_until IS NULL OR s.lease_until <= statement_timestamp())
        ORDER BY s.next_at, s.schedule_id LIMIT 1
        FOR NO KEY UPDATE OF s SKIP LOCKED
    ) AS head
    JOIN cmp_cloud_accounts AS a ON (a.tenant_id, a.account_id) = (available.tenant_id, available.account_id)
    ORDER BY head.next_at, head.schedule_id LIMIT 1
    FOR NO KEY UPDATE OF a SKIP LOCKED
)
SELECT schedule_id FROM first_locked UNION ALL SELECT schedule_id FROM next_locked
