, page AS (
    SELECT id,name,account,region,provider,product,engine,inventory_available,
        jsonb_strip_nulls(jsonb_build_object('status',backup_status,
            'observed_at',CASE WHEN inventory_available AND backup_supported THEN backup_observed_at END,
            'latest_evidence_at',latest_ready_at,
            'schedule_enabled',CASE WHEN inventory_available THEN backup_schedule END,
            'last_refresh_outcome',CASE WHEN inventory_available THEN backup_outcome END,
            'last_refresh_at',CASE WHEN inventory_available THEN backup_finished_at END)) AS backups
    FROM posture
    WHERE (account,region,id)>($9,$10,$11) AND CASE $8
        WHEN 'inventory_unavailable' THEN NOT inventory_available
        WHEN 'backup_attention' THEN backup_status NOT IN ('ready','unsupported')
        WHEN 'refresh_failed' THEN refresh_failed
        ELSE true END
    ORDER BY account,region,id LIMIT $12
)
SELECT transaction_timestamp(),jsonb_build_object(
    'total',count(*),'inventory_unavailable',count(*) FILTER (WHERE NOT inventory_available),
    'refresh_failed',count(*) FILTER (WHERE refresh_failed),
    'backups',jsonb_build_object(
        'ready',count(*) FILTER (WHERE backup_status='ready'),
        'outdated',count(*) FILTER (WHERE backup_status='outdated'),
        'missing',count(*) FILTER (WHERE backup_status='missing'),
        'stale',count(*) FILTER (WHERE backup_status='stale'),
        'unobserved',count(*) FILTER (WHERE backup_status='unobserved'),
        'unsupported',count(*) FILTER (WHERE backup_status='unsupported'))),
    (SELECT COALESCE(jsonb_agg(to_jsonb(page) ORDER BY account,region,id),'[]'::jsonb) FROM page)
FROM posture;
