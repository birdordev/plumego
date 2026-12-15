SELECT day::timestamp AT TIME ZONE 'UTC' AS bucket,
       SUM(requests)::bigint, SUM(bytes_in)::bigint, SUM(bytes_out)::bigint, SUM(page_views)::bigint,
       SUM(redirects)::bigint, SUM(client_errors)::bigint, SUM(server_errors)::bigint, SUM(slow_requests)::bigint, SUM(gateway_blocks)::bigint,
       jsonb_build_array(SUM(latency[1]),SUM(latency[2]),SUM(latency[3]),SUM(latency[4]),SUM(latency[5]),
           SUM(latency[6]),SUM(latency[7]),SUM(latency[8]),SUM(latency[9]))
FROM cmp_local_website_traffic_days
WHERE (tenant_id,project_id,connector_id,site_id)=($1,$2,$3,$4)
  AND day BETWEEN ((transaction_timestamp() AT TIME ZONE 'UTC')::date-($5::integer-1))
      AND (transaction_timestamp() AT TIME ZONE 'UTC')::date
  AND ($6::text='' OR route=$6::text)
GROUP BY day HAVING SUM(requests)>0 ORDER BY day
