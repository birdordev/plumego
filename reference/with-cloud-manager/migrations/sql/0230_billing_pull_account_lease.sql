CREATE INDEX cmp_billing_pull_account_lease
    ON cmp_billing_pull_jobs (tenant_id, account_id, lease_until)
    WHERE lease_until IS NOT NULL;
