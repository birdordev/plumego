WITH points AS NOT MATERIALIZED (
    SELECT date_bin($6::bigint * INTERVAL '1 second', minute, TIMESTAMPTZ '2000-01-01T00:00:00Z') AS bucket,
           minute, details #>> $7::text[] AS sample
    FROM cmp_local_host_samples
    WHERE (tenant_id,project_id,connector_id,resource_id)=($1,$2,$3,$4)
      AND minute>=GREATEST(statement_timestamp()-INTERVAL '7 days',
          COALESCE($10::timestamptz,statement_timestamp())-$5::bigint*INTERVAL '1 second')
      AND ($10::timestamptz IS NULL OR minute<LEAST($10::timestamptz,statement_timestamp()))
      AND details IS NOT NULL
), state_counts AS (
    SELECT bucket, jsonb_object_agg(sample, observations) AS counts
    FROM (
        SELECT bucket, sample, COUNT(*)::integer AS observations
        FROM points
        WHERE $8::boolean AND sample IS NOT NULL
        GROUP BY bucket, sample
    ) AS per_state
    GROUP BY bucket
)
SELECT points.bucket,
       CASE WHEN $9::boolean THEN MAX(CASE WHEN NOT $8::boolean THEN sample::bigint END)
            ELSE ROUND(AVG(CASE WHEN NOT $8::boolean THEN sample::bigint END))::bigint END,
       CASE WHEN $8::boolean THEN (ARRAY_AGG(sample ORDER BY minute DESC))[1] END,
       COUNT(*)::integer, COUNT(*) FILTER (WHERE $8::boolean AND sample='failed')::integer, state_counts.counts
FROM points
LEFT JOIN state_counts USING (bucket)
WHERE sample IS NOT NULL
GROUP BY points.bucket, state_counts.counts
ORDER BY points.bucket
LIMIT 350
