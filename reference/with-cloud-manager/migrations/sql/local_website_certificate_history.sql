SELECT observed_at,available,minimum_hours,gateway,version,sites
FROM cmp_local_website_certificate_history
WHERE (tenant_id,project_id,connector_id,source)=($1,$2,$3,$4)
ORDER BY observed_at DESC LIMIT 64;
