SELECT operation_id, plan->>'kind', plan->>'action', COALESCE(plan->>'source', ''),
       plan->>'resource', status, created_at, COALESCE(receipt->>'state', '')
FROM cmp_local_operations
WHERE (tenant_id, project_id, connector_id) = ($1, $2, $3)
  AND plan->>'target' = $4
  AND plan->>'kind' IN ('workspace-text-edit', 'workspace-recycle', 'workspace-blob-upload',
                        'workspace-copy', 'workspace-move', 'workspace-archive')
  AND ($5 = '' OR plan->>'action' = $5)
  AND ($6 = '' OR status = $6)
  AND ($7 = '' OR strpos(operation_id, $7) > 0
       OR strpos(plan->>'source', $7) > 0 OR strpos(plan->>'resource', $7) > 0
       OR EXISTS (
           SELECT FROM json_array_elements(CASE
               WHEN plan->>'kind' = 'workspace-archive' AND (plan->>'manifest') IS JSON ARRAY
               THEN (plan->>'manifest')::json
               ELSE '[]'::json
           END) AS member
           WHERE strpos(member->>'path', $7) > 0
       ))
  AND ($8::timestamptz IS NULL OR (created_at, operation_id COLLATE "C") < ($8, $9))
ORDER BY created_at DESC, operation_id COLLATE "C" DESC
LIMIT $10;
