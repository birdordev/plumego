SET LOCAL lock_timeout = '2s';

CREATE FUNCTION cmp_copy_account_rollout_revision(
    tenant text, account text, region text, direction text, peer_account text, peer_region text
) RETURNS bigint LANGUAGE sql STABLE AS $$
    SELECT COALESCE((
        SELECT CASE WHEN EXISTS (
            SELECT 1 FROM jsonb_array_elements(p.rules) AS r(rule)
            WHERE rule->>'region'=$3 AND rule->>'action'='copy-image'
            AND (NOT (rule ?| ARRAY['copy_direction','peer_account','peer_region'])
                OR (rule->>'copy_direction'=$4 AND rule->>'peer_account'=$5 AND rule->>'peer_region'=$6))
        ) THEN p.revision ELSE -1 END
        FROM cmp_account_operation_rollouts AS p
        WHERE (p.tenant_id,p.account_id)=($1,$2) ORDER BY p.revision DESC LIMIT 1
    ),0)
$$;

CREATE OR REPLACE FUNCTION cmp_operation_rollout_revisions(op cmp_instance_operations)
RETURNS bigint[] LANGUAGE plpgsql AS $$
DECLARE
    source_account text;
    source_region text;
    target_revision bigint;
    source_revision bigint := 0;
BEGIN
    IF op.action='copy-image' THEN
        SELECT i.source_account,i.source_region INTO STRICT source_account,source_region
        FROM cmp_image_copy_intents i WHERE i.operation_id=op.operation_id;
    END IF;

    PERFORM a.account_id FROM cmp_cloud_accounts a
    WHERE a.tenant_id=op.tenant_id AND a.account_id IN (op.account_id,source_account)
    ORDER BY a.account_id FOR SHARE;

    IF source_account IS NULL THEN
        target_revision := cmp_account_operation_rollout_revision(op.tenant_id,op.account_id,op.region,op.action);
    ELSE
        target_revision := cmp_copy_account_rollout_revision(op.tenant_id,op.account_id,op.region,'destination',source_account,source_region);
        source_revision := cmp_copy_account_rollout_revision(op.tenant_id,source_account,source_region,'source',op.account_id,op.region);
    END IF;
    RETURN ARRAY[target_revision,source_revision];
END;
$$;
