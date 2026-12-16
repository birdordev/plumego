SELECT connector_id,operation_id,status,created_at,
    CASE WHEN status='approved' THEN approved_until END,dispatch_at,plan,receipt,proof,reconciliation
FROM (
    SELECT r.*, CASE
        WHEN dispatch_at IS NULL THEN false
        WHEN status='uncertain' AND plan->>'kind'='site-recovery-drill'
            AND receipt->>'state'='recovery_files_pending' THEN false
        WHEN status='uncertain' THEN true
        WHEN status='claimed' THEN EXISTS (
            SELECT 1 FROM cmp_local_operations op
            WHERE (op.tenant_id,op.project_id,op.connector_id,op.operation_id)
                =(r.tenant_id,r.project_id,r.connector_id,r.operation_id)
              AND op.claim_until<=statement_timestamp()
        )
        ELSE false END AS reconciliation
    FROM cmp_local_recovery_results r
) ledger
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
            WHEN 'overdue' THEN outcome='pending'
            WHEN 'reconciliation' THEN status IN ('claimed','uncertain') AND dispatch_at IS NOT NULL AND reconciliation
            WHEN 'unmeasured' THEN outcome IN ('unmeasured','met','missed')
            WHEN 'missed_rpo' THEN outcome='missed'
            WHEN 'missed_rto' THEN outcome='missed'
            WHEN 'missed_both' THEN outcome='missed'
            ELSE outcome=$9 END
    ORDER BY created_at DESC,connector_id COLLATE "C" DESC,operation_id COLLATE "C" DESC
    LIMIT $13;
