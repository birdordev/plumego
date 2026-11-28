CREATE TABLE cmp_cloud_read_budgets (
    provider text NOT NULL CHECK (provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs')),
    tenant_id text NOT NULL DEFAULT '',
    account_id text NOT NULL DEFAULT '' CHECK (account_id='' OR tenant_id<>''),
    remote_identity text NOT NULL DEFAULT '',
    region text NOT NULL DEFAULT '*',
    api_class text NOT NULL DEFAULT '*' CHECK (api_class IN ('*','identity','control-read','object-read')),
    min_interval_ms integer NOT NULL CHECK (min_interval_ms BETWEEN 1 AND 60000),
    next_at timestamptz NOT NULL DEFAULT '-infinity',
    PRIMARY KEY (provider,tenant_id,account_id,remote_identity,region,api_class)
);

CREATE FUNCTION cmp_reserve_cloud_read(
    p_provider text, p_tenant text, p_account text, p_remote_identity text, p_region text,
    p_api_class text, p_lease_until timestamptz, p_lane_next_at timestamptz
) RETURNS TABLE (lease_valid boolean, retry_at timestamptz, checked_at timestamptz)
LANGUAGE sql VOLATILE
BEGIN ATOMIC
    WITH matched AS MATERIALIZED (
        SELECT tenant_id,account_id,remote_identity,region,api_class,next_at
        FROM cmp_cloud_read_budgets
        WHERE provider=p_provider AND tenant_id IN ('',p_tenant) AND account_id IN ('',p_account)
          AND remote_identity IN ('',p_remote_identity) AND region IN ('*',p_region)
          AND api_class IN ('*',p_api_class) AND p_lease_until>clock_timestamp()
        ORDER BY tenant_id,account_id,remote_identity,region,api_class FOR UPDATE
    ), decision AS MATERIALIZED (
        SELECT greatest(max(next_at),p_lane_next_at) AS retry_at,clock_timestamp() AS checked_at FROM matched
    ), consumed AS (
        UPDATE cmp_cloud_read_budgets AS b
        SET next_at=d.checked_at+b.min_interval_ms*interval '1 millisecond'
        FROM matched AS m CROSS JOIN decision AS d
        WHERE b.provider=p_provider AND (b.tenant_id,b.account_id,b.remote_identity,b.region,b.api_class)=
              (m.tenant_id,m.account_id,m.remote_identity,m.region,m.api_class)
          AND p_lease_until>d.checked_at AND d.retry_at<=d.checked_at
    )
    SELECT coalesce(p_lease_until>checked_at,false),
           CASE WHEN p_lease_until>checked_at AND retry_at>checked_at THEN retry_at END,
           checked_at
    FROM decision;
END;
