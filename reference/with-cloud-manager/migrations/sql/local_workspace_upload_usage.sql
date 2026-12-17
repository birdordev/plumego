WITH existing AS (
    SELECT (u.manifest->>'size')::bigint AS size, u.next_offset, u.queued, u.submitted,
        u.expires_at <= statement_timestamp() AS expired,
        o.status IN ('succeeded','rejected','uncertain','cancelled') IS TRUE AS finished,
        EXISTS (
            SELECT FROM cmp_local_workspace_upload_parts p
            WHERE (p.tenant_id,p.project_id,p.connector_id,p.upload_id)
                = (u.tenant_id,u.project_id,u.connector_id,u.upload_id)
        ) AS has_parts
    FROM cmp_local_workspace_uploads u
    LEFT JOIN cmp_local_operations o
        ON (o.tenant_id,o.project_id,o.connector_id,o.operation_id)
            = (u.tenant_id,u.project_id,u.connector_id,u.upload_id)
    WHERE (u.tenant_id,u.project_id)=($1,$2) AND ($3 OR NOT u.queued)
), classified AS (
    SELECT *, NOT queued AND NOT expired AND NOT finished AS active FROM existing
)
SELECT count(*) FILTER (WHERE active),
    COALESCE(sum(size) FILTER (WHERE active OR has_parts),0),
    count(*) FILTER (WHERE queued AND NOT expired),
    count(*) FILTER (WHERE active AND NOT submitted AND next_offset<size),
    count(*) FILTER (WHERE active AND NOT submitted AND next_offset=size),
    count(*) FILTER (WHERE active AND submitted),
    count(*) FILTER (WHERE expired),
    count(*) FILTER (WHERE NOT active AND has_parts),
    COALESCE(sum(size) FILTER (WHERE NOT active AND has_parts),0)
FROM classified;
