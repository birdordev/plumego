SET LOCAL lock_timeout = '2s';

CREATE OR REPLACE FUNCTION cmp_account_operation_rollout_revision(
    tenant text, account text, region text, action text
) RETURNS bigint LANGUAGE sql STABLE AS $$
    SELECT COALESCE((
        SELECT CASE
            WHEN a.provider='kubernetes-site' AND
                (a.mode<>'write_enabled' OR p.revision IS NULL OR $4 NOT IN ('scale-workload','restart-workload')
                 OR split_part(COALESCE(a.remote_identity,''),':',3)<>$3) THEN -1
            WHEN p.revision IS NULL THEN 0
            WHEN p.rules @> jsonb_build_array(jsonb_build_object('region',$3,'action',$4)) THEN p.revision
            ELSE -1 END
        FROM cmp_cloud_accounts AS a LEFT JOIN LATERAL (
            SELECT r.revision,r.rules FROM cmp_account_operation_rollouts AS r
            WHERE (r.tenant_id,r.account_id)=(a.tenant_id,a.account_id)
            ORDER BY r.revision DESC LIMIT 1
        ) AS p ON true
        WHERE (a.tenant_id,a.account_id)=($1,$2)
    ),0)
$$;
