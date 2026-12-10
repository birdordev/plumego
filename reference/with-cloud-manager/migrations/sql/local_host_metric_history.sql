WITH points AS (
    SELECT date_bin($6::bigint * INTERVAL '1 second', minute, TIMESTAMPTZ '2000-01-01T00:00:00Z') AS bucket,
           minute, details #>> $7::text[] AS sample
    FROM cmp_local_host_samples
    WHERE (tenant_id,project_id,connector_id,resource_id)=($1,$2,$3,$4)
      AND minute>=statement_timestamp()-$5::bigint * INTERVAL '1 second'
      AND details IS NOT NULL
)
SELECT bucket, ROUND(AVG(CASE WHEN NOT $8::boolean THEN sample::bigint END))::bigint,
       CASE WHEN $8::boolean THEN (ARRAY_AGG(sample ORDER BY minute DESC))[1] END,
       COUNT(*)::integer, COUNT(*) FILTER (WHERE $8::boolean AND sample='failed')::integer
FROM points
WHERE sample IS NOT NULL
GROUP BY bucket
ORDER BY bucket
LIMIT 350
