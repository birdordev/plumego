, accounts AS MATERIALIZED (
    SELECT account_id,rule,
        bool_or(COALESCE(state IN ('unconfigured','disabled','suspended','partial','public_read','public_write','public_admin','finding'),false)) AS has_finding,
        bool_and(COALESCE(state IN ('aes256','sm4','kms','enabled','no_public_grant','aligned'),false)) AS all_protected
    FROM observations GROUP BY account_id,rule
), resolved AS (
    UPDATE cmp_project_alerts AS a
    SET resolved_at=GREATEST(clock_timestamp(),a.opened_at,a.acknowledged_at),revision=a.revision+1,
        resolution_reason=CASE WHEN a.rule IN ('bucket_public_access_block_incomplete','bucket_replication_not_active',
            'bucket_lifecycle_expiration_configured','bucket_retention_incomplete') THEN
            CASE WHEN EXISTS (SELECT 1 FROM accounts AS current WHERE (current.account_id,current.rule)=(a.account_id,a.rule))
                THEN 'aligned' ELSE 'monitoring_ended' END
        END
    WHERE (a.tenant_id,a.project_id)=($1,$2) AND a.resolved_at IS NULL
        AND a.rule IN ('bucket_encryption_unconfigured','bucket_versioning_inactive','bucket_acl_public','bucket_public_access_block_incomplete',
            'bucket_replication_not_active','bucket_lifecycle_expiration_configured','bucket_retention_incomplete')
        AND NOT EXISTS (SELECT 1 FROM accounts AS current
            WHERE (current.account_id,current.rule)=(a.account_id,a.rule) AND NOT current.all_protected)
)
INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
SELECT $1,$2,a.rule,a.account_id,'object-bucket',a.account_id,'global',
    CASE a.rule WHEN 'bucket_encryption_unconfigured' THEN 'encryption_unconfigured'
         WHEN 'bucket_versioning_inactive' THEN 'versioning_inactive'
         WHEN 'bucket_acl_public' THEN 'acl_public'
         WHEN 'bucket_public_access_block_incomplete' THEN 'public_access_block_incomplete'
         WHEN 'bucket_replication_not_active' THEN 'replication_not_active'
         WHEN 'bucket_lifecycle_expiration_configured' THEN 'lifecycle_expiration_configured'
         WHEN 'bucket_retention_incomplete' THEN 'retention_incomplete' END
FROM accounts AS a WHERE a.has_finding
ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING;
