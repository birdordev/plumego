SELECT date_bin($6::bigint * INTERVAL '1 second', minute, TIMESTAMPTZ '2000-01-01T00:00:00Z') AS bucket,
       SUM(requests)::bigint, SUM(bytes_in)::bigint, SUM(bytes_out)::bigint, SUM(page_views)::bigint,
       SUM(redirects)::bigint, SUM(client_errors)::bigint, SUM(server_errors)::bigint, SUM(slow_requests)::bigint, SUM(gateway_blocks)::bigint,
       jsonb_build_array(SUM(latency[1]),SUM(latency[2]),SUM(latency[3]),SUM(latency[4]),SUM(latency[5]),
           SUM(latency[6]),SUM(latency[7]),SUM(latency[8]),SUM(latency[9]))
FROM cmp_local_website_traffic_minutes
WHERE (tenant_id,project_id,connector_id,site_id)=($1,$2,$3,$4)
  AND minute>=transaction_timestamp()-$5::bigint * INTERVAL '1 second'
  AND ($7::text='' OR route=$7::text)
GROUP BY bucket ORDER BY bucket LIMIT 350
