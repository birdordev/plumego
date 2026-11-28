CREATE TABLE cmp_billing_read_budgets (
    provider text NOT NULL CHECK (provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs')),
    tenant_id text NOT NULL DEFAULT '',
    account_id text NOT NULL DEFAULT '' CHECK (account_id='' OR tenant_id<>''),
    region text NOT NULL DEFAULT '*',
    source text NOT NULL DEFAULT '' CHECK (source IN ('','native','focus-1.0')),
    method text NOT NULL DEFAULT '*' CHECK (method IN ('*','head','get')),
    min_interval_ms integer NOT NULL CHECK (min_interval_ms BETWEEN 1 AND 60000),
    next_at timestamptz NOT NULL DEFAULT '-infinity',
    PRIMARY KEY (provider,tenant_id,account_id,region,source,method)
);
