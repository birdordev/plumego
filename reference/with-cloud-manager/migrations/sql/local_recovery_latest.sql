SELECT DISTINCT ON (connector_id,plan->>'kind',plan->>'target')
    connector_id,operation_id,status,created_at,NULL::timestamptz,dispatch_at,plan,receipt,proof,false AS reconciliation
FROM cmp_local_recovery_results
WHERE (tenant_id,project_id)=($1,$2) AND dispatch_at IS NOT NULL
  AND status IN ('succeeded','rejected') AND outcome <> 'unbudgeted'
ORDER BY connector_id,plan->>'kind',plan->>'target',dispatch_at DESC,operation_id COLLATE "C" DESC;
