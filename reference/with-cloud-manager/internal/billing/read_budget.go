package billing

import (
	"context"
	"database/sql"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const ReadBudgetMigration = "0180_billing_read_budgets"

type billingReadDeferred struct{ retryAt time.Time }

func (*billingReadDeferred) Error() string { return "billing object read deferred by local budget" }

type budgetedPullReader struct {
	puller  Puller
	claim   pullClaim
	started bool
}

func (r *budgetedPullReader) Head(ctx context.Context, key, match string) (provider.ObjectMeta, error) {
	if err := r.beforeRequest(ctx, "head"); err != nil {
		return provider.ObjectMeta{}, err
	}
	return r.puller.reader.Head(ctx, key, match)
}

func (r *budgetedPullReader) Read(ctx context.Context, key string, meta provider.ObjectMeta, limit int64) ([]byte, error) {
	if err := r.beforeRequest(ctx, "get"); err != nil {
		return nil, err
	}
	return r.puller.reader.Read(ctx, key, meta, limit)
}

func (r *budgetedPullReader) beforeRequest(ctx context.Context, method string) error {
	first := !r.started
	r.started = true
	for {
		retryAt, wait, err := r.puller.reserveReadRequest(ctx, r.claim, method)
		if err != nil {
			return err
		}
		if wait == 0 {
			return ctx.Err()
		}
		deadline, bounded := ctx.Deadline()
		if first || !bounded || time.Until(deadline) <= wait {
			return &billingReadDeferred{retryAt: retryAt}
		}
		select {
		case <-ctx.Done():
			return &billingReadDeferred{retryAt: retryAt}
		case <-time.After(wait):
		}
	}
}

func (p Puller) reserveReadRequest(ctx context.Context, claim pullClaim, method string) (time.Time, time.Duration, error) {
	var leased, authorized bool
	var retryAt sql.NullTime
	var waitMillis int64
	err := p.store.db.QueryRowContext(ctx, `WITH active AS MATERIALIZED (
		SELECT tenant_id,project_id,account_id,lease_until FROM cmp_billing_pull_jobs AS j
		WHERE (j.job_id,j.generation,j.profile_digest,j.lease_token)=($1,$2,$3,$4::uuid)
		  AND j.outcome='pulling' AND j.lease_until>clock_timestamp()
		FOR SHARE OF j
	), authorized AS MATERIALIZED (
		SELECT j.lease_until FROM active AS j
		JOIN cmp_cloud_accounts AS a USING (tenant_id,project_id,account_id)
		WHERE (a.provider,a.remote_identity,a.credential_revision)=($5,$6,$7)
		  AND a.mode IN ('read_only','write_enabled')
		FOR SHARE OF a
	), matched AS MATERIALIZED (
		SELECT tenant_id,account_id,region,source,method,next_at FROM cmp_billing_read_budgets
		WHERE provider=$5 AND tenant_id IN ('',$8) AND account_id IN ('',$9)
		  AND region IN ('*',$10) AND source IN ('',$11) AND method IN ('*',$12)
		  AND EXISTS (SELECT 1 FROM authorized)
		ORDER BY tenant_id,account_id,region,source,method FOR UPDATE
	), decision AS MATERIALIZED (
		SELECT * FROM cmp_reserve_cloud_read($5,$8,$9,$6,$10,'object-read',
			(SELECT lease_until FROM authorized),(SELECT max(next_at) FROM matched))
	), consumed AS (
		UPDATE cmp_billing_read_budgets AS b
		SET next_at=d.checked_at+b.min_interval_ms*interval '1 millisecond'
		FROM matched AS m CROSS JOIN decision AS d
		WHERE b.provider=$5 AND (b.tenant_id,b.account_id,b.region,b.source,b.method)=(m.tenant_id,m.account_id,m.region,m.source,m.method)
		  AND d.lease_valid AND d.retry_at IS NULL
	)
	SELECT EXISTS (SELECT 1 FROM active WHERE lease_until>checked_at),lease_valid,
		retry_at,coalesce(ceil(extract(epoch FROM retry_at-checked_at)*1000)::bigint,0)
	FROM decision`, p.id, p.job.Generation, p.digest, claim.token, claim.bound.provider, claim.bound.remote, claim.bound.revision,
		p.job.Tenant, p.job.Account, p.job.Region, p.job.Source, method).Scan(&leased, &authorized, &retryAt, &waitMillis)
	if err == nil {
		switch {
		case !leased:
			err = ErrPullLease
		case !authorized:
			err = identity.ErrForbidden
		}
	}
	return retryAt.Time, time.Duration(waitMillis) * time.Millisecond, err
}

func (p Puller) deferRead(ctx context.Context, claim pullClaim, retryAt time.Time) (PullStatus, error) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var result PullStatus
	err := dbutil.WithTransaction(cleanup, p.store.db, nil, func(tx *sql.Tx) error {
		if err := p.requireBoundClaim(cleanup, tx, claim); err != nil {
			return err
		}
		err := scanPullStatus(tx.QueryRowContext(cleanup, `UPDATE cmp_billing_pull_jobs
			SET next_at=GREATEST(next_at,clock_timestamp(),$2),lease_token=NULL,lease_until=NULL,outcome='deferred',
				attempted_at=$3
			WHERE job_id=$1 AND lease_until>clock_timestamp()
			RETURNING `+pullStatusFields, p.id, retryAt, claim.status.AttemptedAt), &result)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrPullLease
		}
		return err
	})
	return result, err
}
