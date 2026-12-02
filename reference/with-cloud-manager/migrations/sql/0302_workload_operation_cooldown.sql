SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_workload_operation_cooldowns (
    scope_id bigint NOT NULL,
    external_id text NOT NULL,
    retry_at timestamptz NOT NULL,
    PRIMARY KEY (scope_id,external_id),
    FOREIGN KEY (scope_id,external_id) REFERENCES cmp_inventory_objects ON DELETE CASCADE
);

CREATE OR REPLACE VIEW cmp_operation_account_wait AS
SELECT o.operation_id AS task_id,c.retry_at
FROM cmp_instance_operations AS o
JOIN cmp_operation_account_cooldowns AS c USING (tenant_id,account_id)
WHERE o.status IN ('queued','applying','observing')
  AND o.action NOT IN ('scale-workload','restart-workload')
UNION ALL
SELECT i.operation_id AS task_id,c.retry_at
FROM cmp_image_copy_intents AS i
JOIN cmp_operation_account_cooldowns AS c ON (c.tenant_id,c.account_id)=(i.tenant_id,i.source_account)
UNION ALL
SELECT o.operation_id,b.next_at
FROM cmp_instance_operations AS o
JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
JOIN cmp_operation_dispatch_budgets AS b ON b.provider=a.provider
    AND b.tenant_id IN ('',o.tenant_id) AND b.account_id IN ('',o.account_id)
    AND b.region IN ('*',o.region) AND b.action IN ('',o.action)
WHERE o.status='queued' AND o.action NOT IN ('scale-workload','restart-workload') AND b.next_at>statement_timestamp()
UNION ALL
SELECT o.operation_id,c.retry_at
FROM cmp_instance_operations AS o
JOIN cmp_workload_operation_cooldowns AS c USING (scope_id,external_id)
WHERE o.status IN ('queued','applying','observing') AND o.action IN ('scale-workload','restart-workload')
  AND c.retry_at>statement_timestamp();
