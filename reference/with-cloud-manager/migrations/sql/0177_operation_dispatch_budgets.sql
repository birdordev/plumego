SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_operation_dispatch_budgets (
    provider text NOT NULL CHECK (provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs')),
    tenant_id text NOT NULL DEFAULT '',
    account_id text NOT NULL DEFAULT '' CHECK (account_id='' OR tenant_id<>''),
    region text NOT NULL DEFAULT '*',
    action text NOT NULL DEFAULT '',
    min_interval_ms integer NOT NULL CHECK (min_interval_ms BETWEEN 1 AND 3600000),
    next_at timestamptz NOT NULL DEFAULT '-infinity',
    PRIMARY KEY (provider,tenant_id,account_id,region,action)
);

CREATE OR REPLACE VIEW cmp_operation_account_wait AS
SELECT o.operation_id AS task_id,c.retry_at
FROM cmp_instance_operations AS o
JOIN cmp_operation_account_cooldowns AS c USING (tenant_id,account_id)
WHERE o.status IN ('queued','applying','observing')
  AND o.action <> 'scale-workload'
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
WHERE o.status='queued' AND o.action<>'scale-workload' AND b.next_at>statement_timestamp();
