SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_billing_cost_center_budgets (
    budget_id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    period date NOT NULL CHECK (extract(day FROM period)=1),
    source text NOT NULL CHECK (source IN ('native','focus-1.0')),
    currency text NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    basis text NOT NULL CHECK (basis IN ('billed','effective')),
    center text NOT NULL CHECK (center ~ '^[a-z0-9][a-z0-9_-]{0,63}$'),
    amount numeric(38,12) NOT NULL CHECK (amount > 0 AND amount <> 'NaN'::numeric),
    warning_percent integer NOT NULL CHECK (warning_percent BETWEEN 1 AND 99),
    enabled boolean NOT NULL,
    project_accounts text[] NOT NULL CHECK (cardinality(project_accounts) BETWEEN 1 AND 100 AND array_position(project_accounts,NULL) IS NULL),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY (tenant_id,project_id) REFERENCES cmp_projects,
    UNIQUE (tenant_id,project_id,period,source,currency,basis,center)
);

CREATE UNIQUE INDEX cmp_billing_cost_center_budget_active_alert ON cmp_project_alerts
    (tenant_id,project_id,subject_id) WHERE resource_kind='billing-cost-center-budget' AND resolved_at IS NULL;

CREATE VIEW cmp_billing_cost_center_budget_status AS
SELECT b.*, coverage.observed_accounts, coverage.accounts,
    CASE WHEN coverage.observed_accounts=cardinality(b.project_accounts) THEN coverage.amount END AS spend,
    CASE
        WHEN NOT b.enabled THEN 'inactive'
        WHEN coverage.observed_accounts<>cardinality(b.project_accounts) THEN 'unavailable'
        WHEN coverage.amount>=b.amount THEN 'exceeded'
        WHEN coverage.amount*100>=b.amount*b.warning_percent THEN 'warning'
        ELSE 'normal'
    END AS state
FROM cmp_billing_cost_center_budgets AS b
CROSS JOIN LATERAL (
    SELECT count(*) FILTER (WHERE checked.issue IS NULL) AS observed_accounts,
        sum(charge.amount) FILTER (WHERE checked.issue IS NULL) AS amount,
        jsonb_agg(jsonb_strip_nulls(jsonb_build_object(
            'account',selected.account_id,'report_revision',r.revision::text,'allocation_revision',v.revision::text,
            'state',COALESCE(checked.issue,'observed'),'amount',CASE WHEN checked.issue IS NULL THEN charge.amount::text END
        )) ORDER BY selected.account_id) AS accounts
    FROM unnest(b.project_accounts) AS selected(account_id)
    LEFT JOIN cmp_cloud_accounts AS a
      ON (a.tenant_id,a.project_id,a.account_id)=(b.tenant_id,b.project_id,selected.account_id)
         AND a.mode IN ('read_only','write_enabled')
         AND a.provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs')
    LEFT JOIN LATERAL (
        SELECT id,revision FROM cmp_billing_reports
        WHERE (tenant_id,project_id,account_id,period,source,provider)=(b.tenant_id,b.project_id,a.account_id,b.period,b.source,a.provider)
        ORDER BY revision DESC LIMIT 1
    ) AS r ON true
    LEFT JOIN cmp_billing_totals AS original ON (original.report_id,original.currency)=(r.id,b.currency)
    LEFT JOIN LATERAL (
        SELECT allocation_id,revision,policy FROM cmp_billing_allocations
        WHERE report_id=r.id ORDER BY revision DESC LIMIT 1
    ) AS v ON true
    LEFT JOIN cmp_billing_allocation_totals AS target ON (target.allocation_id,target.currency,target.center)=(v.allocation_id,b.currency,b.center)
    CROSS JOIN LATERAL (
        SELECT sum(t.billed) AS billed,
            CASE WHEN count(t.effective)=count(*) THEN sum(t.effective) END AS effective,
            CASE WHEN count(t.list_cost)=count(*) THEN sum(t.list_cost) END AS list_cost
        FROM cmp_billing_allocation_totals AS t
        WHERE (t.allocation_id,t.currency)=(v.allocation_id,b.currency)
    ) AS balanced
    CROSS JOIN LATERAL (SELECT CASE
        WHEN target.center IS NULL THEN 0::numeric
        WHEN b.basis='billed' THEN target.billed
        ELSE target.effective END AS amount) AS charge
    CROSS JOIN LATERAL (SELECT CASE
        WHEN a.account_id IS NULL THEN 'account_unavailable'
        WHEN r.id IS NULL THEN 'report_missing'
        WHEN original.billed IS NULL THEN 'amount_missing'
        WHEN v.allocation_id IS NULL THEN 'allocation_missing'
        WHEN balanced.billed IS DISTINCT FROM original.billed OR balanced.effective IS DISTINCT FROM original.effective
            OR balanced.list_cost IS DISTINCT FROM original.list_cost THEN 'allocation_inconsistent'
        WHEN target.center IS NULL AND NOT (
            (b.center='unallocated' AND NOT (v.policy ? 'default')) OR
            jsonb_path_exists(v.policy,'$.default[*] ? (@.center == $center)',jsonb_build_object('center',b.center)) OR
            jsonb_path_exists(v.policy,'$.rules[*].shares[*] ? (@.center == $center)',jsonb_build_object('center',b.center))
        ) THEN 'center_missing'
        WHEN charge.amount IS NULL THEN 'amount_missing'
    END AS issue) AS checked
) AS coverage;

CREATE VIEW cmp_billing_project_budget_lookup AS
SELECT budget_id,tenant_id,project_id,period,source,currency,basis,''::text AS center,amount,
    warning_percent,enabled,revision,updated_at,state,spend,observed_accounts,accounts
FROM cmp_billing_project_budget_status
UNION ALL
SELECT budget_id,tenant_id,project_id,period,source,currency,basis,center,amount,
    warning_percent,enabled,revision,updated_at,state,spend,observed_accounts,accounts
FROM cmp_billing_cost_center_budget_status;

CREATE OR REPLACE FUNCTION cmp_guard_billing_budget_resolution() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    budget_state text;
BEGIN
    CASE OLD.resource_kind
    WHEN 'billing-cost-center-budget' THEN
        SELECT state INTO STRICT budget_state FROM cmp_billing_cost_center_budget_status
        WHERE budget_id=OLD.subject_id::uuid AND (tenant_id,project_id)=(OLD.tenant_id,OLD.project_id);
    WHEN 'billing-project-budget' THEN
        SELECT state INTO STRICT budget_state FROM cmp_billing_project_budget_status
        WHERE budget_id=OLD.subject_id::uuid AND (tenant_id,project_id)=(OLD.tenant_id,OLD.project_id);
    ELSE
        SELECT state INTO STRICT budget_state FROM cmp_billing_budget_status
        WHERE budget_id=OLD.subject_id::uuid AND (tenant_id,project_id)=(OLD.tenant_id,OLD.project_id);
    END CASE;
    IF budget_state='unavailable' OR OLD.rule='billing_budget_' || budget_state THEN
        RETURN NULL;
    END IF;
    RETURN NEW;
END;
$$;
