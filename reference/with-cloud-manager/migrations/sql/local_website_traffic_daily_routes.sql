SELECT route,SUM(requests)::bigint,SUM(client_errors)::bigint,SUM(server_errors)::bigint,SUM(gateway_blocks)::bigint
FROM cmp_local_website_traffic_days
WHERE (tenant_id,project_id,connector_id,site_id)=($1,$2,$3,$4)
  AND day BETWEEN ((transaction_timestamp() AT TIME ZONE 'UTC')::date-($5::integer-1))
      AND (transaction_timestamp() AT TIME ZONE 'UTC')::date
GROUP BY route HAVING SUM(requests)>0 ORDER BY SUM(requests) DESC,route LIMIT 20
