INSERT INTO cmp_local_website_traffic_minutes AS old
    (tenant_id,project_id,connector_id,site_id,minute,route,requests,bytes_in,bytes_out,page_views,
     redirects,client_errors,server_errors,slow_requests,latency,gateway_blocks)
SELECT $1,$2,$3,$4,at,route,requests,bytes_in,bytes_out,page_views,redirects,client_errors,server_errors,slow_requests,latency,COALESCE(gateway_blocks,0)
FROM jsonb_to_recordset($5::jsonb) AS bucket(at timestamptz,route text,requests bigint,bytes_in bigint,
    bytes_out bigint,page_views bigint,redirects bigint,client_errors bigint,server_errors bigint,
    slow_requests bigint,latency bigint[],gateway_blocks bigint)
ON CONFLICT (tenant_id,project_id,connector_id,site_id,minute,route) DO UPDATE
SET requests=old.requests+EXCLUDED.requests,bytes_in=old.bytes_in+EXCLUDED.bytes_in,bytes_out=old.bytes_out+EXCLUDED.bytes_out,
    page_views=old.page_views+EXCLUDED.page_views,redirects=old.redirects+EXCLUDED.redirects,
    client_errors=old.client_errors+EXCLUDED.client_errors,server_errors=old.server_errors+EXCLUDED.server_errors,
    slow_requests=old.slow_requests+EXCLUDED.slow_requests,
    gateway_blocks=old.gateway_blocks+EXCLUDED.gateway_blocks,
    latency=ARRAY(SELECT old.latency[i]+EXCLUDED.latency[i] FROM generate_series(1,9) AS i)
