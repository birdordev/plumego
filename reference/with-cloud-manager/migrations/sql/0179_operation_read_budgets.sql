CREATE TABLE cmp_operation_read_budgets (
    provider text NOT NULL CHECK (provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs')),
    tenant_id text NOT NULL DEFAULT '',
    account_id text NOT NULL DEFAULT '' CHECK (account_id='' OR tenant_id<>''),
    region text NOT NULL DEFAULT '*',
    api_class text NOT NULL CHECK (api_class IN ('identity','preflight','observation')),
    action text NOT NULL DEFAULT '',
    min_interval_ms integer NOT NULL CHECK (min_interval_ms BETWEEN 1 AND 60000),
    next_at timestamptz NOT NULL DEFAULT '-infinity',
    PRIMARY KEY (provider,tenant_id,account_id,region,api_class,action)
);
