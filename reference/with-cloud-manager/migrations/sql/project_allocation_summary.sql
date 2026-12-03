WITH current_accounts AS MATERIALIZED (
    SELECT a.account_id,a.provider,r.id AS report_id,r.revision AS report_revision,r.digest,r.row_count,
        report.billed,report.effective,report.list_cost,v.allocation_id,v.revision AS allocation_revision,v.policy_digest
    FROM cmp_cloud_accounts AS a
    LEFT JOIN LATERAL (
        SELECT id,revision,digest,row_count
        FROM cmp_billing_reports
        WHERE (tenant_id,project_id,account_id,period,source,provider)=($1,$2,a.account_id,$3::date,$4,a.provider)
        ORDER BY revision DESC LIMIT 1
    ) AS r ON true
    LEFT JOIN cmp_billing_totals AS report ON (report.report_id,report.currency)=(r.id,$5)
    LEFT JOIN LATERAL (
        SELECT allocation_id,revision,policy_digest
        FROM cmp_billing_allocations
        WHERE report_id=r.id
        ORDER BY revision DESC LIMIT 1
    ) AS v ON true
    WHERE (a.tenant_id,a.project_id)=($1,$2)
      AND a.mode IN ('read_only','write_enabled')
      AND a.provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs')
      AND ($6='' OR a.provider=$6)
), allocation_rows AS MATERIALIZED (
    SELECT a.account_id,t.center,t.billed,t.effective,t.list_cost
    FROM current_accounts AS a
    JOIN cmp_billing_allocation_totals AS t ON (t.allocation_id,t.currency)=(a.allocation_id,$5)
    WHERE a.billed IS NOT NULL
), balances AS (
    SELECT account_id,sum(billed) AS billed,
        CASE WHEN count(effective)=count(*) THEN sum(effective) END AS effective,
        CASE WHEN count(list_cost)=count(*) THEN sum(list_cost) END AS list_cost
    FROM allocation_rows
    GROUP BY account_id
), coverage AS MATERIALIZED (
    SELECT a.*,
        CASE
            WHEN a.report_id IS NULL THEN 'missing_report'
            WHEN a.billed IS NULL THEN 'no_currency'
            WHEN a.allocation_id IS NULL THEN 'missing_allocation'
            WHEN b.billed IS DISTINCT FROM a.billed OR b.effective IS DISTINCT FROM a.effective
                OR b.list_cost IS DISTINCT FROM a.list_cost THEN 'inconsistent_allocation'
            ELSE 'allocated'
        END AS state
    FROM current_accounts AS a LEFT JOIN balances AS b USING (account_id)
), center_totals AS (
    SELECT r.center,count(*) AS accounts,sum(r.billed) AS billed,
        CASE WHEN count(r.effective)=count(*) THEN sum(r.effective) END AS effective,
        CASE WHEN count(r.list_cost)=count(*) THEN sum(r.list_cost) END AS list_cost
    FROM allocation_rows AS r JOIN coverage AS a USING (account_id)
    WHERE a.state='allocated'
    GROUP BY r.center
), account_page AS (
    SELECT * FROM coverage
    WHERE $7='' OR account_id COLLATE "C">$7
    ORDER BY account_id COLLATE "C" LIMIT $9
), center_page AS (
    SELECT * FROM center_totals
    WHERE $8='' OR center COLLATE "C">$8
    ORDER BY center COLLATE "C" LIMIT $9
)
SELECT transaction_timestamp(),
    (SELECT jsonb_strip_nulls(jsonb_build_object(
        'eligible_accounts',count(*),'published_accounts',count(report_id),'currency_accounts',count(billed),
        'allocated_accounts',count(*) FILTER (WHERE state='allocated'),
        'inconsistent_accounts',count(*) FILTER (WHERE state='inconsistent_allocation'),
        'reported_billed_cost',sum(billed)::text,
        'allocated_billed_cost',(sum(billed) FILTER (WHERE state='allocated'))::text
    )) FROM coverage),
    COALESCE((SELECT jsonb_agg(jsonb_strip_nulls(jsonb_build_object(
        'account',account_id,'provider',provider,'state',state,'billed_cost',billed::text,
        'report',CASE WHEN report_id IS NOT NULL THEN jsonb_build_object(
            'revision',report_revision::text,'sha256',digest,'rows',row_count) END,
        'allocation',CASE WHEN allocation_id IS NOT NULL THEN jsonb_build_object(
            'revision',allocation_revision::text,'policy_sha256',policy_digest) END
    )) ORDER BY account_id COLLATE "C") FROM account_page),'[]'::jsonb),
    COALESCE((SELECT jsonb_agg(jsonb_strip_nulls(jsonb_build_object(
        'center',center,'accounts',accounts,'billed_cost',billed::text,'effective_cost',effective::text,'list_cost',list_cost::text
    )) ORDER BY center COLLATE "C") FROM center_page),'[]'::jsonb)
