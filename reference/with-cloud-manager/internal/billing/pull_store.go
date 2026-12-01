package billing

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgretry"
)

var observationDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

const pullStatusFields = `outcome,generation,COALESCE(observation,''),report_revision,next_at,attempted_at,failures`

type pullClaim struct {
	token    string
	expected int64
	bound    binding
	status   PullStatus
}

func scanPullStatus(scanner interface{ Scan(...any) error }, status *PullStatus, extra ...any) error {
	return scanner.Scan(append([]any{&status.Outcome, &status.Generation, &status.Observation, &status.ReportRevision,
		&status.NextAt, &status.AttemptedAt, &status.Failures}, extra...)...)
}

func (p Puller) claim(ctx context.Context, force bool) (pullClaim, error) {
	ctx, cancel := context.WithTimeout(ctx, pgretry.QueryTimeout)
	defer cancel()
	var claim pullClaim
	err := dbutil.WithTransaction(ctx, p.store.db, nil, func(tx *sql.Tx) error {
		job := p.job
		if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_billing_pull_jobs
			(job_id,tenant_id,project_id,account_id,source,period,generation,profile_digest)
			SELECT $1,$2,$3,$4,$5,$6::date,$7,$8
			FROM cmp_cloud_accounts WHERE (tenant_id,project_id,account_id,provider)=($2,$3,$4,$9)
			ON CONFLICT DO NOTHING`,
			p.id, job.Tenant, job.Project, job.Account, job.Source, job.Period+"-01", job.Generation, p.digest, job.Manifest.Provider); err != nil {
			return err
		}
		var profile string
		var leased, due bool
		err := scanPullStatus(tx.QueryRowContext(ctx, "SELECT "+pullStatusFields+`,profile_digest,
			COALESCE(lease_until>clock_timestamp(),false),next_at<=clock_timestamp()
			FROM cmp_billing_pull_jobs WHERE job_id=$1 AND (tenant_id,project_id,account_id,source,period)=($2,$3,$4,$5,$6::date)
			FOR UPDATE`, p.id, job.Tenant, job.Project, job.Account, job.Source, job.Period+"-01"), &claim.status, &profile, &leased, &due)
		if errors.Is(err, sql.ErrNoRows) {
			return identity.ErrForbidden
		}
		if err != nil {
			return err
		}
		if claim.status.Generation > job.Generation || claim.status.Generation == job.Generation && profile != p.digest {
			return ErrPullProfile
		}
		if claim.status.Generation < job.Generation {
			err := scanPullStatus(tx.QueryRowContext(ctx, `UPDATE cmp_billing_pull_jobs SET generation=$2,profile_digest=$3,
				lease_token=NULL,lease_until=NULL,next_at=clock_timestamp(),attempted_at=NULL,failures=0,
				outcome='pending',observation=NULL,report_revision=NULL WHERE job_id=$1 RETURNING `+pullStatusFields,
				p.id, job.Generation, p.digest), &claim.status)
			if err != nil {
				return err
			}
			leased, due = false, true
		}
		if leased || !due && !force {
			return nil
		}
		bound, err := accountBinding(ctx, tx, job.Key, true)
		if errors.Is(err, identity.ErrForbidden) || err == nil && bound.provider != job.Manifest.Provider {
			return scanPullStatus(tx.QueryRowContext(ctx, `UPDATE cmp_billing_pull_jobs SET outcome='account_unavailable',
				next_at=clock_timestamp()+make_interval(secs=>$2), attempted_at=clock_timestamp(),
				lease_token=NULL,lease_until=NULL WHERE job_id=$1 RETURNING `+pullStatusFields, p.id, job.IntervalSeconds), &claim.status)
		}
		if err != nil {
			return err
		}
		// 取得账号行锁后再读取其他租约，确保能看到上一个领取事务已提交的变更。
		var accountBusy bool
		var retryAt sql.NullTime
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_billing_pull_jobs
			WHERE (tenant_id,account_id)=($1,$2) AND job_id<>$3 AND lease_until>clock_timestamp()),
			(SELECT retry_at FROM cmp_billing_pull_cooldowns WHERE (tenant_id,account_id)=($1,$2) AND retry_at>clock_timestamp())`,
			job.Tenant, job.Account, p.id).Scan(&accountBusy, &retryAt); err != nil {
			return err
		}
		if accountBusy {
			return ErrPullAccountBusy
		}
		if retryAt.Valid {
			return &PullAccountCooldown{RetryAt: retryAt.Time}
		}
		claim.bound = bound
		current, err := findReport(ctx, tx, job.Key, 0)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		claim.expected = current.report.Revision
		var token string
		if err := tx.QueryRowContext(ctx, `UPDATE cmp_billing_pull_jobs SET lease_token=gen_random_uuid(),
			lease_until=clock_timestamp()+make_interval(secs=>$2),attempted_at=clock_timestamp(),outcome='pulling'
			WHERE job_id=$1 RETURNING lease_token`, p.id, int(pullLease.Seconds())).Scan(&token); err != nil {
			return err
		}
		claim.token = token
		return nil
	})
	if err == nil {
		return claim, nil
	}
	if ctx.Err() != nil {
		return claim, errors.Join(err, ctx.Err())
	}
	if claim.token == "" || !pgretry.Retryable(err) {
		return claim, err
	}
	// 已读回租约标识。提交响应丢失时只沿用主库确认仍有效的原租约。
	var active bool
	verifyErr := pgretry.Retry(ctx, func(ctx context.Context) error {
		var primary bool
		readErr := p.store.db.QueryRowContext(ctx, `SELECT NOT pg_is_in_recovery(), EXISTS (
			SELECT 1 FROM cmp_billing_pull_jobs AS j JOIN cmp_cloud_accounts AS a USING (tenant_id,project_id,account_id)
			WHERE (j.job_id,j.generation,j.profile_digest,j.lease_token)=($1,$2,$3,$4::uuid)
			  AND j.outcome='pulling' AND j.lease_until>clock_timestamp()
			  AND (a.provider,a.remote_identity,a.credential_revision)=($5,$6,$7)
			  AND a.mode IN ('read_only','write_enabled')
		)`, p.id, p.job.Generation, p.digest, claim.token, claim.bound.provider, claim.bound.remote, claim.bound.revision).Scan(&primary, &active)
		if readErr != nil {
			return readErr
		}
		if !primary {
			return err
		}
		return nil
	})
	if verifyErr != nil || !active {
		return claim, errors.Join(err, verifyErr)
	}
	return claim, nil
}

func (p Puller) requireBoundClaim(ctx context.Context, tx *sql.Tx, claim pullClaim) error {
	var valid bool
	err := tx.QueryRowContext(ctx, `SELECT lease_until>clock_timestamp() FROM cmp_billing_pull_jobs
		WHERE (job_id,generation,profile_digest,lease_token)=($1,$2,$3,$4::uuid)
		AND outcome='pulling' FOR UPDATE`, p.id, p.job.Generation, p.digest, claim.token).Scan(&valid)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !valid {
		return ErrPullLease
	}
	if err != nil {
		return err
	}
	bound, err := accountBinding(ctx, tx, p.job.Key, true)
	if err != nil {
		return err
	}
	if bound != claim.bound {
		return identity.ErrForbidden
	}
	return nil
}

func (p Puller) releasePull(ctx context.Context, claim pullClaim) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	outcome := claim.status.Outcome
	if outcome == "pulling" {
		outcome = "pending"
	}
	return dbutil.WithTransaction(ctx, p.store.db, nil, func(tx *sql.Tx) error {
		err := p.requireBoundClaim(ctx, tx, claim)
		if errors.Is(err, ErrPullLease) || errors.Is(err, identity.ErrForbidden) {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE cmp_billing_pull_jobs
			SET lease_token=NULL,lease_until=NULL,outcome=$2,attempted_at=$3
			WHERE job_id=$1 AND lease_until>clock_timestamp()`, p.id, outcome, claim.status.AttemptedAt)
		return err
	})
}

func (p Puller) settle(ctx context.Context, claim pullClaim, finish func(context.Context, *sql.Tx) (PullStatus, error)) (PullStatus, error) {
	var status PullStatus
	err := pgretry.Retry(ctx, func(ctx context.Context) error {
		status = PullStatus{}
		err := dbutil.WithTransaction(ctx, p.store.db, nil, func(tx *sql.Tx) error {
			if err := p.requireBoundClaim(ctx, tx, claim); err != nil {
				return err
			}
			finished, err := finish(ctx, tx)
			if err == nil {
				status = finished
			}
			return err
		})
		if err == nil || status.Outcome == "" || !pgretry.Retryable(err) {
			return err
		}
		// 结算的所有写入已完成。先核对主库的提交结果，再重试原租约下的事务。
		var committed bool
		verifyErr := pgretry.Retry(ctx, func(ctx context.Context) error {
			var primary bool
			readErr := p.store.db.QueryRowContext(ctx, `SELECT NOT pg_is_in_recovery(), EXISTS (
				SELECT 1 FROM cmp_billing_pull_jobs
				WHERE (job_id,generation,profile_digest,outcome,next_at,failures)=($1,$2,$3,$4,$5,$6)
				  AND COALESCE(observation,'')=$7 AND report_revision IS NOT DISTINCT FROM $8
				  AND attempted_at IS NOT DISTINCT FROM $9 AND lease_token IS NULL AND lease_until IS NULL
			)`, p.id, status.Generation, p.digest, status.Outcome, status.NextAt, status.Failures,
				status.Observation, status.ReportRevision, status.AttemptedAt).Scan(&primary, &committed)
			if readErr != nil {
				return readErr
			}
			if !primary {
				return err
			}
			return nil
		})
		if verifyErr != nil || !committed {
			return errors.Join(err, verifyErr)
		}
		return nil
	})
	return status, err
}

func (p Puller) finishPull(ctx context.Context, tx *sql.Tx, claim pullClaim, outcome string, delay, failures int, observation string, revision *int64) (PullStatus, error) {
	var status PullStatus
	err := scanPullStatus(tx.QueryRowContext(ctx, `UPDATE cmp_billing_pull_jobs SET
		next_at=clock_timestamp()+make_interval(secs=>$4),lease_token=NULL,lease_until=NULL,outcome=$5,failures=$6,
		observation=NULLIF($7,''),report_revision=$8
		WHERE (job_id,generation,lease_token)=($1,$2,$3::uuid) AND lease_until>clock_timestamp()
		RETURNING `+pullStatusFields, p.id, p.job.Generation, claim.token, delay, outcome, failures, observation, revision), &status)
	if errors.Is(err, sql.ErrNoRows) {
		return PullStatus{}, ErrPullLease
	}
	return status, err
}

func (s Store) PullStatus(ctx context.Context, key Key) (PullStatus, error) {
	if !key.Valid() {
		return PullStatus{}, ErrInvalid
	}
	var status PullStatus
	err := dbutil.WithTransaction(ctx, s.db, readOnly(), func(tx *sql.Tx) error {
		if _, err := accountBinding(ctx, tx, key, false); err != nil {
			return err
		}
		err := scanPullStatus(tx.QueryRowContext(ctx, "SELECT "+pullStatusFields+` FROM cmp_billing_pull_jobs WHERE job_id=$1`,
			pullJobID(key)), &status)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return status, err
}

func (s Store) PulledObject(ctx context.Context, key Key, observation string, number int) ([]byte, error) {
	if !key.Valid() || !observationDigest.MatchString(observation) || number < 0 || number > MaxParts {
		return nil, ErrInvalid
	}
	var raw []byte
	err := dbutil.WithTransaction(ctx, s.db, readOnly(), func(tx *sql.Tx) error {
		if _, err := accountBinding(ctx, tx, key, false); err != nil {
			return err
		}
		var digest string
		var row *sql.Row
		if number == 0 {
			row = tx.QueryRowContext(ctx, `SELECT completion_raw,completion_sha256 FROM cmp_billing_pull_batches
				WHERE (job_id,observation)=($1,$2) AND completion_sha256 IS NOT NULL`, pullJobID(key), observation)
		} else {
			row = tx.QueryRowContext(ctx, `SELECT raw,digest FROM cmp_billing_pull_objects
				WHERE (job_id,observation,object_no)=($1,$2,$3)`, pullJobID(key), observation, number)
		}
		err := row.Scan(&raw, &digest)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if digestOf(raw) != digest {
			return ErrCorrupt
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return raw, nil
}
