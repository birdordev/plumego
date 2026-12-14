SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_local_website_traffic_days (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    site_id text NOT NULL,
    day date NOT NULL,
    route text NOT NULL,
    requests bigint NOT NULL,
    bytes_in bigint NOT NULL,
    bytes_out bigint NOT NULL,
    page_views bigint NOT NULL,
    redirects bigint NOT NULL,
    client_errors bigint NOT NULL,
    server_errors bigint NOT NULL,
    slow_requests bigint NOT NULL,
    latency bigint[] NOT NULL CHECK (cardinality(latency)=9),
    PRIMARY KEY (tenant_id,project_id,connector_id,site_id,day,route),
    FOREIGN KEY (tenant_id,project_id,connector_id,site_id)
        REFERENCES cmp_local_website_traffic_sources (tenant_id,project_id,connector_id,site_id) ON DELETE CASCADE
);

CREATE INDEX cmp_website_traffic_days_expiration ON cmp_local_website_traffic_days (tenant_id,project_id,day);

CREATE FUNCTION cmp_merge_website_traffic_days() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    prior cmp_local_website_traffic_minutes[] := '{}';
BEGIN
    IF TG_OP = 'UPDATE' THEN
        SELECT COALESCE(array_agg(previous), '{}') INTO prior FROM previous_minutes previous;
    END IF;

    INSERT INTO cmp_local_website_traffic_days AS accumulated
        (tenant_id,project_id,connector_id,site_id,day,route,requests,bytes_in,bytes_out,page_views,
         redirects,client_errors,server_errors,slow_requests,latency)
    SELECT tenant_id,project_id,connector_id,site_id,(minute AT TIME ZONE 'UTC')::date,route,
           SUM(direction*requests),SUM(direction*bytes_in),SUM(direction*bytes_out),SUM(direction*page_views),
           SUM(direction*redirects),SUM(direction*client_errors),SUM(direction*server_errors),SUM(direction*slow_requests),
           ARRAY[SUM(direction*latency[1]),SUM(direction*latency[2]),SUM(direction*latency[3]),
                 SUM(direction*latency[4]),SUM(direction*latency[5]),SUM(direction*latency[6]),
                 SUM(direction*latency[7]),SUM(direction*latency[8]),SUM(direction*latency[9])]::bigint[]
    FROM (
        SELECT m.*,1 AS direction FROM incoming_minutes m
        UNION ALL
        SELECT m.*,-1 AS direction FROM unnest(prior) m
    ) changes
    WHERE (minute AT TIME ZONE 'UTC')::date>=(statement_timestamp() AT TIME ZONE 'UTC')::date-89
    GROUP BY tenant_id,project_id,connector_id,site_id,(minute AT TIME ZONE 'UTC')::date,route
    ORDER BY tenant_id,project_id,connector_id,site_id,(minute AT TIME ZONE 'UTC')::date,route
    ON CONFLICT (tenant_id,project_id,connector_id,site_id,day,route) DO UPDATE
    SET requests=accumulated.requests+EXCLUDED.requests,bytes_in=accumulated.bytes_in+EXCLUDED.bytes_in,bytes_out=accumulated.bytes_out+EXCLUDED.bytes_out,
        page_views=accumulated.page_views+EXCLUDED.page_views,redirects=accumulated.redirects+EXCLUDED.redirects,
        client_errors=accumulated.client_errors+EXCLUDED.client_errors,server_errors=accumulated.server_errors+EXCLUDED.server_errors,
        slow_requests=accumulated.slow_requests+EXCLUDED.slow_requests,
        latency=ARRAY(SELECT accumulated.latency[i]+EXCLUDED.latency[i] FROM generate_series(1,9) AS i);
    RETURN NULL;
END
$$;

-- 创建触发器时锁住分钟写入，回填与后续增量在同一次迁移提交处分开。
CREATE TRIGGER cmp_website_traffic_days_insert AFTER INSERT ON cmp_local_website_traffic_minutes
    REFERENCING NEW TABLE AS incoming_minutes FOR EACH STATEMENT EXECUTE FUNCTION cmp_merge_website_traffic_days();

CREATE TRIGGER cmp_website_traffic_days_update AFTER UPDATE ON cmp_local_website_traffic_minutes
    REFERENCING NEW TABLE AS incoming_minutes OLD TABLE AS previous_minutes
    FOR EACH STATEMENT EXECUTE FUNCTION cmp_merge_website_traffic_days();

INSERT INTO cmp_local_website_traffic_days
    (tenant_id,project_id,connector_id,site_id,day,route,requests,bytes_in,bytes_out,page_views,
     redirects,client_errors,server_errors,slow_requests,latency)
SELECT tenant_id,project_id,connector_id,site_id,(minute AT TIME ZONE 'UTC')::date,route,
       SUM(requests),SUM(bytes_in),SUM(bytes_out),SUM(page_views),SUM(redirects),
       SUM(client_errors),SUM(server_errors),SUM(slow_requests),
       ARRAY[SUM(latency[1]),SUM(latency[2]),SUM(latency[3]),SUM(latency[4]),SUM(latency[5]),
             SUM(latency[6]),SUM(latency[7]),SUM(latency[8]),SUM(latency[9])]::bigint[]
FROM cmp_local_website_traffic_minutes
WHERE (minute AT TIME ZONE 'UTC')::date>=(statement_timestamp() AT TIME ZONE 'UTC')::date-89
GROUP BY tenant_id,project_id,connector_id,site_id,(minute AT TIME ZONE 'UTC')::date,route;
