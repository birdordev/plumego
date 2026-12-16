SELECT connector_id,operation_id,status,created_at,
    CASE WHEN status='approved' THEN approved_until END,dispatch_at,plan,receipt,proof
FROM cmp_local_recovery_results
    WHERE (tenant_id,project_id)=($1,$2)
        AND ($3='' OR connector_id=$3)
        AND ($4='' OR CASE WHEN plan->>'kind'='site-project-release' THEN 'site-project-data-restore' ELSE plan->>'kind' END=$4)
        AND ($5='' OR status=$5)
        AND ($10::timestamptz IS NULL OR created_at >= $10)
        AND ($11::timestamptz IS NULL OR created_at < $11)
        AND ($6::timestamptz IS NULL OR (created_at,connector_id COLLATE "C",operation_id COLLATE "C")<($6,$7::text,$8::text))
        AND ($12='' OR plan->>'target'=$12)
        AND CASE $9
            WHEN '' THEN true
            WHEN 'unmeasured' THEN outcome IN ('unmeasured','met','missed')
            WHEN 'missed_rpo' THEN outcome='missed'
            WHEN 'missed_rto' THEN outcome='missed'
            WHEN 'missed_both' THEN outcome='missed'
            ELSE outcome=$9 END
    ORDER BY created_at DESC,connector_id COLLATE "C" DESC,operation_id COLLATE "C" DESC
    LIMIT 51;
