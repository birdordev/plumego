SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_website_traffic_minutes
    ADD COLUMN gateway_blocks bigint NOT NULL DEFAULT 0,
    ADD CONSTRAINT cmp_website_traffic_minutes_gateway_blocks CHECK (gateway_blocks BETWEEN 0 AND client_errors) NOT VALID;

ALTER TABLE cmp_local_website_traffic_days
    ADD COLUMN gateway_blocks bigint NOT NULL DEFAULT 0,
    ADD CONSTRAINT cmp_website_traffic_days_gateway_blocks CHECK (gateway_blocks BETWEEN 0 AND client_errors) NOT VALID;

CREATE OR REPLACE FUNCTION cmp_merge_website_traffic_days() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    prior cmp_local_website_traffic_minutes[] := '{}';
BEGIN
    IF TG_OP = 'UPDATE' THEN
        SELECT COALESCE(array_agg(previous), '{}') INTO prior FROM previous_minutes previous;
    END IF;

    INSERT INTO cmp_local_website_traffic_days AS accumulated
        (tenant_id,project_id,connector_id,site_id,day,route,requests,bytes_in,bytes_out,page_views,
         redirects,client_errors,server_errors,slow_requests,latency,gateway_blocks)
    SELECT tenant_id,project_id,connector_id,site_id,(minute AT TIME ZONE 'UTC')::date,route,
           SUM(direction*requests),SUM(direction*bytes_in),SUM(direction*bytes_out),SUM(direction*page_views),
           SUM(direction*redirects),SUM(direction*client_errors),SUM(direction*server_errors),SUM(direction*slow_requests),
           ARRAY[SUM(direction*latency[1]),SUM(direction*latency[2]),SUM(direction*latency[3]),
                 SUM(direction*latency[4]),SUM(direction*latency[5]),SUM(direction*latency[6]),
                 SUM(direction*latency[7]),SUM(direction*latency[8]),SUM(direction*latency[9])]::bigint[],SUM(direction*gateway_blocks)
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
        gateway_blocks=accumulated.gateway_blocks+EXCLUDED.gateway_blocks,
        latency=ARRAY(SELECT accumulated.latency[i]+EXCLUDED.latency[i] FROM generate_series(1,9) AS i);
    RETURN NULL;
END
$$;
