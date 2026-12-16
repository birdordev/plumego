WITH page AS MATERIALIZED (
    SELECT connector_id,operation_id,status,created_at,approved_until,plan,receipt,proof
    FROM cmp_local_recovery_results
    WHERE (tenant_id,project_id)=($1,$2)
        AND ($3='' OR connector_id=$3)
        AND ($4='' OR CASE WHEN plan->>'kind'='site-project-release' THEN 'site-project-data-restore' ELSE plan->>'kind' END=$4)
        AND ($5='' OR status=$5)
        AND ($10::timestamptz IS NULL OR created_at >= $10)
        AND ($11::timestamptz IS NULL OR created_at < $11)
        AND ($6::timestamptz IS NULL OR (created_at,connector_id COLLATE "C",operation_id COLLATE "C")<($6,$7::text,$8::text))
        AND ($9='' OR outcome=$9)
    ORDER BY created_at DESC,connector_id COLLATE "C" DESC,operation_id COLLATE "C" DESC
    LIMIT 51
)
SELECT connector_id,operation_id,
    CASE WHEN plan->>'kind'='site-project-release' THEN 'site-project-data-restore' ELSE plan->>'kind' END,
    plan->>'target',status,created_at,
    CASE WHEN status='approved' THEN approved_until END,COALESCE(receipt->>'state',''),
    COALESCE(plan->>'manifest',''),plan->>'sha256',proof
FROM page
ORDER BY created_at DESC,connector_id COLLATE "C" DESC,operation_id COLLATE "C" DESC;
