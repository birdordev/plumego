package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgretry"
	"with-cloud-manager/internal/provider"
)

type pullObservation struct {
	digest     string
	objects    []pulledObject
	completion *pullCompletion
}

type pulledReport struct {
	pullObservation
	prepared preparedReport
}

func (p Puller) RunOnce(ctx context.Context, force bool) (PullStatus, error) {
	claim, err := p.claim(ctx, force)
	if claim.token == "" {
		return claim.status, err
	}
	status := claim.status
	if err == nil {
		status, err = p.runClaim(ctx, claim)
	}
	if err == nil || ctx.Err() == nil {
		return status, err
	}
	if releaseErr := p.releasePull(ctx, claim); releaseErr != nil {
		return PullStatus{}, errors.Join(ctx.Err(), ErrPullRelease)
	}
	return PullStatus{}, ctx.Err()
}

func (p Puller) runClaim(ctx context.Context, claim pullClaim) (PullStatus, error) {
	fetchCtx, cancel := context.WithTimeout(ctx, pullTimeout)
	defer cancel()
	p.reader = &budgetedPullReader{puller: p, claim: claim}
	observation, err := p.inspect(fetchCtx)
	if err == nil && observation.digest == claim.status.Observation {
		return p.finishWithoutReport(ctx, claim, "unchanged", nil)
	}
	if err == nil {
		var report pulledReport
		report, err = p.download(fetchCtx, claim, observation)
		if err == nil {
			status, publishErr := p.publish(fetchCtx, claim, report)
			if publishErr == nil {
				return status, nil
			}
			if errors.Is(publishErr, ErrPullLease) || errors.Is(publishErr, ErrPullProfile) || errors.Is(publishErr, identity.ErrForbidden) {
				return PullStatus{}, publishErr
			}
			err = publishErr
		}
	}
	if ctx.Err() != nil {
		return PullStatus{}, ctx.Err()
	}
	var deferred *billingReadDeferred
	if errors.As(err, &deferred) {
		return p.deferRead(ctx, claim, deferred.retryAt)
	}
	if errors.Is(err, ErrPullLease) {
		return PullStatus{}, err
	}
	return p.finishWithoutReport(ctx, claim, pullFailure(err), err)
}

func (p Puller) inspect(ctx context.Context) (pullObservation, error) {
	result := pullObservation{objects: make([]pulledObject, 0, len(p.job.Objects))}
	var size int64
	if p.job.CompletionManifest != "" {
		meta, err := p.reader.Head(ctx, p.job.CompletionManifest, "")
		if err != nil {
			return pullObservation{}, err
		}
		if meta.Bytes < 1 || meta.Bytes > maxCompletionBytes {
			return pullObservation{}, provider.ErrObjectSize
		}
		if meta.ETag == "" {
			return pullObservation{}, ErrPullArchive
		}
		result.completion = &pullCompletion{ObjectMeta: meta}
		size = meta.Bytes
	}
	for _, object := range p.job.Objects {
		meta, err := p.reader.Head(ctx, object.Key, "")
		if err != nil {
			return pullObservation{}, err
		}
		if meta.Bytes < 1 || meta.Bytes > MaxTotalBytes-size || (object.Format == pullCSV && meta.Bytes > MaxPartBytes) {
			return pullObservation{}, provider.ErrObjectSize
		}
		size += meta.Bytes
		result.objects = append(result.objects, pulledObject{PullObject: object, ObjectMeta: meta})
	}
	digest, err := result.observationDigest(p.digest)
	if err != nil {
		return pullObservation{}, err
	}
	result.digest = digest
	return result, nil
}

func (o pullObservation) observationDigest(profileDigest string) (string, error) {
	data, err := json.Marshal(o.objects)
	if err != nil {
		return "", err
	}
	evidence := append([]byte(profileDigest+"\x00"), data...)
	if o.completion != nil {
		marker, err := json.Marshal(o.completion.ObjectMeta)
		if err != nil {
			return "", err
		}
		evidence = append(append(evidence, 0), marker...)
	}
	return digestOf(evidence), nil
}

func (p Puller) download(ctx context.Context, claim pullClaim, observation pullObservation) (pulledReport, error) {
	digests, err := p.readCompletion(ctx, observation)
	if err != nil {
		return pulledReport{}, err
	}
	var bill expandedBill
	for i := range observation.objects {
		object := &observation.objects[i]
		raw, err := p.reader.Read(ctx, object.Key, object.ObjectMeta, MaxTotalBytes)
		if err != nil {
			return pulledReport{}, err
		}
		if int64(len(raw)) != object.Bytes {
			return pulledReport{}, provider.ErrObjectChanged
		}
		object.digest = digestOf(raw)
		if object.SHA256 != "" && object.digest != object.SHA256 {
			return pulledReport{}, ErrPullArchive
		}
		if digests != nil && object.digest != digests[object.Key] {
			return pulledReport{}, provider.ErrObjectChanged
		}
		object.raw = raw
		if err := bill.appendObject(ctx, *object); err != nil {
			return pulledReport{}, err
		}
	}
	for _, object := range observation.objects {
		meta, err := p.reader.Head(ctx, object.Key, object.ETag)
		if err != nil {
			return pulledReport{}, err
		}
		if meta != object.ObjectMeta {
			return pulledReport{}, provider.ErrObjectChanged
		}
	}
	if marker := observation.completion; marker != nil {
		meta, err := p.reader.Head(ctx, p.job.CompletionManifest, marker.ETag)
		if err != nil {
			return pulledReport{}, err
		}
		if meta != marker.ObjectMeta {
			return pulledReport{}, provider.ErrObjectChanged
		}
	}
	prepared, err := prepareReport(ctx, p.job.Key, p.job.Manifest, claim.bound.remote, bill.parts)
	if err != nil {
		return pulledReport{}, err
	}
	if prepared.rows == 0 {
		return pulledReport{}, ErrPullArchive
	}
	return pulledReport{pullObservation: observation, prepared: prepared}, nil
}

func (p Puller) publish(ctx context.Context, claim pullClaim, report pulledReport) (PullStatus, error) {
	var status PullStatus
	err := pgretry.Retry(ctx, func(ctx context.Context) error {
		var err error
		status, err = p.publishOnce(ctx, claim, report)
		if err == nil || status.Outcome == "" || !pgretry.Retryable(err) {
			return err
		}
		// 完成行已读回，只有提交结果不确定。先核对原结算再考虑重试事务。
		var committed bool
		verifyErr := pgretry.Retry(ctx, func(ctx context.Context) error {
			var primary bool
			readErr := p.store.db.QueryRowContext(ctx, `SELECT NOT pg_is_in_recovery(), EXISTS (
				SELECT 1 FROM cmp_billing_pull_jobs
				WHERE (job_id,generation,profile_digest,observation,report_revision)=($1,$2,$3,$4,$5)
				  AND (outcome,next_at,attempted_at)=($6,$7,$8) AND lease_token IS NULL
			)`, p.id, status.Generation, p.digest, status.Observation, status.ReportRevision,
				status.Outcome, status.NextAt, status.AttemptedAt).Scan(&primary, &committed)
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

func (p Puller) publishOnce(ctx context.Context, claim pullClaim, report pulledReport) (PullStatus, error) {
	var status PullStatus
	err := dbutil.WithTransaction(ctx, p.store.db, nil, func(tx *sql.Tx) error {
		if err := p.requireBoundClaim(ctx, tx, claim); err != nil {
			return err
		}
		entry, err := publishReport(ctx, tx, p.job.Key, claim.bound.provider, claim.expected, report.prepared)
		if err != nil {
			return err
		}
		if err := p.archive(ctx, tx, entry.id, report); err != nil {
			return err
		}
		outcome := "published"
		if entry.report.Replayed {
			outcome = "replayed"
		}
		if !entry.report.Current {
			outcome = "historical"
		}
		finished, err := p.finishPull(ctx, tx, claim, outcome, p.job.IntervalSeconds, 0, report.digest, &entry.report.Revision)
		if err == nil {
			status = finished
		}
		return err
	})
	return status, err
}

func (p Puller) archive(ctx context.Context, tx *sql.Tx, reportID string, report pulledReport) error {
	var completionETag, completionDigest string
	var completionRaw []byte
	if marker := report.completion; marker != nil {
		completionETag, completionDigest, completionRaw = marker.ETag, digestOf(marker.raw), marker.raw
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO cmp_billing_pull_batches(job_id,observation,report_id,generation,region,bucket,
		completion_key,completion_etag,completion_sha256,completion_raw,profile_retained,profile_raw)
		VALUES ($1,$2,$3,$4,$5,$6,NULLIF($7,''),NULLIF($8,''),NULLIF($9,''),$10,true,$11)
		ON CONFLICT (job_id,observation) DO NOTHING`,
		p.id, report.digest, reportID, p.job.Generation, p.job.Region, p.job.Bucket,
		p.job.CompletionManifest, completionETag, completionDigest, completionRaw, p.profile)
	if err != nil {
		return err
	}
	added, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if added == 0 {
		var same bool
		if err := tx.QueryRowContext(ctx, `SELECT report_id=$3::uuid AND completion_sha256 IS NOT DISTINCT FROM NULLIF($4,'')
			AND (profile_raw IS NULL OR profile_raw=$5) FROM cmp_billing_pull_batches WHERE (job_id,observation)=($1,$2)`,
			p.id, report.digest, reportID, completionDigest, p.profile).Scan(&same); err != nil {
			return err
		}
		if !same {
			return ErrCorrupt
		}
		return nil
	}
	for i, object := range report.objects {
		entries, err := json.Marshal(object.Entries)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_billing_pull_objects
			(job_id,observation,object_no,object_key,format,etag,entries,digest,raw)
			VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9)`, p.id, report.digest, i+1, object.Key, object.Format,
			object.ETag, entries, object.digest, object.raw); err != nil {
			return err
		}
	}
	return nil
}

func (p Puller) finishWithoutReport(ctx context.Context, claim pullClaim, outcome string, cause error) (PullStatus, error) {
	delay, failures := p.job.IntervalSeconds, 0
	var cooldown int
	if cause != nil {
		failures = min(claim.status.Failures, 30) + 1
		delay = max(delay, min(3600, 30*(1<<min(failures, 7))))
		var failure *provider.Failure
		if errors.As(cause, &failure) {
			retry := min(max(failure.RetryAfter, 0), MaxPullInterval*time.Second)
			seconds := int((retry + time.Second - 1) / time.Second)
			delay = max(delay, seconds)
			if outcome == "throttled" {
				cooldown = max(15, seconds)
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var status PullStatus
	err := dbutil.WithTransaction(ctx, p.store.db, nil, func(tx *sql.Tx) error {
		if err := p.requireBoundClaim(ctx, tx, claim); err != nil {
			return err
		}
		var err error
		status, err = p.finishPull(ctx, tx, claim, outcome, delay, failures, claim.status.Observation, claim.status.ReportRevision)
		if err != nil || cooldown == 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cmp_billing_pull_cooldowns (tenant_id,account_id,retry_at)
			VALUES ($1,$2,clock_timestamp()+make_interval(secs=>$3))
			ON CONFLICT (tenant_id,account_id) DO UPDATE
			SET retry_at=GREATEST(cmp_billing_pull_cooldowns.retry_at,EXCLUDED.retry_at)`, p.job.Tenant, p.job.Account, cooldown)
		return err
	})
	return status, err
}

func pullFailure(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timed_out"
	case errors.Is(err, provider.ErrObjectChanged):
		return "object_changed"
	case errors.Is(err, provider.ErrObjectSize), errors.Is(err, ErrPullArchive), errors.Is(err, ErrInvalid):
		return "invalid_export"
	case errors.Is(err, ErrConflict):
		return "report_changed"
	case errors.Is(err, identity.ErrForbidden):
		return "account_unavailable"
	}
	var failure *provider.Failure
	if errors.As(err, &failure) {
		switch failure.Kind {
		case provider.Throttled:
			return "throttled"
		case provider.Unauthorized:
			return "denied"
		case provider.Absent:
			return "not_found"
		case provider.InvalidResponse:
			return "invalid_export"
		case provider.Transient:
			return "transport_failed"
		}
	}
	return "storage_failed"
}
