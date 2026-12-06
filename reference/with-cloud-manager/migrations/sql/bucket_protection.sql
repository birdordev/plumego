, posture AS MATERIALIZED (
    SELECT *,
        CASE WHEN NOT inventory_available OR encryption_time IS NULL THEN 'unobserved'
             WHEN encryption_time < transaction_timestamp() - make_interval(secs => $6::integer) THEN 'stale'
             ELSE 'fresh' END AS encryption_status,
        CASE WHEN NOT inventory_available OR versioning_time IS NULL THEN 'unobserved'
             WHEN versioning_time < transaction_timestamp() - make_interval(secs => $6::integer) THEN 'stale'
             ELSE 'fresh' END AS versioning_status,
        CASE WHEN NOT inventory_available OR acl_time IS NULL THEN 'unobserved'
             WHEN acl_time < transaction_timestamp() - make_interval(secs => $6::integer) THEN 'stale'
             ELSE 'fresh' END AS acl_status,
        CASE WHEN provider NOT IN ('alibaba-ecs','huawei-ecs') THEN 'not_applicable'
             WHEN NOT inventory_available OR block_time IS NULL THEN 'unobserved'
             WHEN block_time < transaction_timestamp() - make_interval(secs => $6::integer) THEN 'stale'
             ELSE 'fresh' END AS block_status,
        CASE WHEN NOT inventory_available OR replication_time IS NULL THEN 'unobserved'
             WHEN replication_time < transaction_timestamp() - make_interval(secs => $6::integer) THEN 'stale'
             ELSE 'fresh' END AS replication_status,
        CASE WHEN NOT inventory_available OR lifecycle_time IS NULL THEN 'unobserved'
             WHEN lifecycle_time < transaction_timestamp() - make_interval(secs => $6::integer) THEN 'stale'
             ELSE 'fresh' END AS lifecycle_status,
        CASE WHEN NOT inventory_available OR retention_time IS NULL THEN 'unobserved'
             WHEN retention_time < transaction_timestamp() - make_interval(secs => $6::integer) THEN 'stale'
             ELSE 'fresh' END AS retention_status,
        CASE WHEN lifecycle_state='active' THEN COALESCE(
            (jsonb_typeof(lifecycle_current_expiration)='number' AND lifecycle_current_expiration > '0'::jsonb)
            OR (jsonb_typeof(lifecycle_previous_expiration)='number' AND lifecycle_previous_expiration > '0'::jsonb), false)
            ELSE false END AS lifecycle_expiration_configured
    FROM visible
), page AS (
    SELECT id,name,account,provider,location,inventory_available,
        jsonb_strip_nulls(jsonb_build_object('status', encryption_status,
            'state', CASE WHEN inventory_available THEN encryption_state END,
            'observed_at', CASE WHEN inventory_available THEN encryption_time END)) AS encryption,
        jsonb_strip_nulls(jsonb_build_object('status', versioning_status,
            'state', CASE WHEN inventory_available THEN versioning_state END,
            'observed_at', CASE WHEN inventory_available THEN versioning_time END)) AS versioning,
        jsonb_strip_nulls(jsonb_build_object('status', acl_status,
            'state', CASE WHEN inventory_available THEN acl_state END,
            'observed_at', CASE WHEN inventory_available THEN acl_time END)) AS acl,
        jsonb_strip_nulls(jsonb_build_object('status', block_status,
            'state', CASE WHEN block_status IN ('fresh','stale') THEN block_state END,
            'observed_at', CASE WHEN block_status IN ('fresh','stale') THEN block_time END)) AS public_access_block,
        jsonb_strip_nulls(jsonb_build_object('status', replication_status,
            'state', CASE WHEN inventory_available THEN replication_state END,
            'observed_at', CASE WHEN inventory_available THEN replication_time END)) AS replication,
        jsonb_strip_nulls(jsonb_build_object('status', lifecycle_status,
            'state', CASE WHEN inventory_available THEN lifecycle_state END,
            'observed_at', CASE WHEN inventory_available THEN lifecycle_time END,
            'expiration_configured', CASE WHEN lifecycle_status IN ('fresh','stale') THEN lifecycle_expiration_configured END)) AS lifecycle,
        jsonb_strip_nulls(jsonb_build_object('status', retention_status,
            'state', CASE WHEN inventory_available THEN retention_state END,
            'observed_at', CASE WHEN inventory_available THEN retention_time END)) AS retention
    FROM posture
    WHERE (account,id) > ($8,$9) AND CASE $7
        WHEN 'inventory_unavailable' THEN NOT inventory_available
        WHEN 'encryption_unconfigured' THEN encryption_status='fresh' AND encryption_state='unconfigured'
        WHEN 'versioning_inactive' THEN versioning_status='fresh' AND versioning_state IN ('disabled','suspended')
        WHEN 'encryption_needs_observation' THEN encryption_status<>'fresh'
        WHEN 'versioning_needs_observation' THEN versioning_status<>'fresh'
        WHEN 'acl_public' THEN acl_status='fresh' AND acl_state IN ('public_read','public_write','public_admin')
        WHEN 'acl_needs_observation' THEN acl_status<>'fresh'
        WHEN 'public_access_block_incomplete' THEN block_status='fresh' AND block_state IN ('partial','disabled')
        WHEN 'public_access_block_needs_observation' THEN block_status IN ('stale','unobserved')
        WHEN 'replication_not_active' THEN replication_status='fresh' AND replication_state<>'active'
        WHEN 'replication_needs_observation' THEN replication_status<>'fresh'
        WHEN 'lifecycle_expiration_configured' THEN lifecycle_status='fresh' AND lifecycle_expiration_configured
        WHEN 'lifecycle_needs_observation' THEN lifecycle_status<>'fresh'
        WHEN 'retention_unconfigured' THEN retention_status='fresh' AND retention_state='unconfigured'
        WHEN 'retention_pending_lock' THEN retention_status='fresh' AND retention_state='bucket_in_progress'
        WHEN 'retention_needs_observation' THEN retention_status<>'fresh'
        ELSE true END
    ORDER BY account,id LIMIT $10
)
SELECT transaction_timestamp(), count(*), count(*) FILTER (WHERE NOT inventory_available),
    count(*) FILTER (WHERE encryption_status='fresh'),
    count(*) FILTER (WHERE encryption_status='stale'),
    count(*) FILTER (WHERE encryption_status='unobserved'),
    count(*) FILTER (WHERE encryption_status='fresh' AND encryption_state='unconfigured'),
    count(*) FILTER (WHERE versioning_status='fresh'),
    count(*) FILTER (WHERE versioning_status='stale'),
    count(*) FILTER (WHERE versioning_status='unobserved'),
    count(*) FILTER (WHERE versioning_status='fresh' AND versioning_state IN ('disabled','suspended')),
    count(*) FILTER (WHERE acl_status='fresh'),
    count(*) FILTER (WHERE acl_status='stale'),
    count(*) FILTER (WHERE acl_status='unobserved'),
    count(*) FILTER (WHERE acl_status='fresh' AND acl_state IN ('public_read','public_write','public_admin')),
    count(*) FILTER (WHERE block_status='fresh'),
    count(*) FILTER (WHERE block_status='stale'),
    count(*) FILTER (WHERE block_status='unobserved'),
    count(*) FILTER (WHERE block_status='fresh' AND block_state IN ('partial','disabled')),
    count(*) FILTER (WHERE block_status='not_applicable'),
    count(*) FILTER (WHERE replication_status='fresh'),
    count(*) FILTER (WHERE replication_status='stale'),
    count(*) FILTER (WHERE replication_status='unobserved'),
    count(*) FILTER (WHERE replication_status='fresh' AND replication_state<>'active'),
    count(*) FILTER (WHERE lifecycle_status='fresh'),
    count(*) FILTER (WHERE lifecycle_status='stale'),
    count(*) FILTER (WHERE lifecycle_status='unobserved'),
    count(*) FILTER (WHERE lifecycle_status='fresh' AND lifecycle_expiration_configured),
    count(*) FILTER (WHERE retention_status='fresh'),
    count(*) FILTER (WHERE retention_status='stale'),
    count(*) FILTER (WHERE retention_status='unobserved'),
    count(*) FILTER (WHERE retention_status='fresh' AND retention_state IN ('unconfigured','bucket_in_progress')),
    (SELECT COALESCE(jsonb_agg(to_jsonb(page) ORDER BY account,id),'[]'::jsonb) FROM page)
FROM posture
