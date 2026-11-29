package billing

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

type pullFixture struct {
	raw   []byte
	etag  string
	err   error
	reads int
}

func (f *pullFixture) Head(_ context.Context, _ string, match string) (provider.ObjectMeta, error) {
	if f.err != nil {
		return provider.ObjectMeta{}, f.err
	}
	if match != "" && match != f.etag {
		return provider.ObjectMeta{}, provider.ErrObjectChanged
	}
	return provider.ObjectMeta{ETag: f.etag, Bytes: int64(len(f.raw))}, nil
}

func (f *pullFixture) Read(_ context.Context, _ string, meta provider.ObjectMeta, _ int64) ([]byte, error) {
	f.reads++
	if meta.ETag != f.etag {
		return nil, provider.ErrObjectChanged
	}
	return f.raw, nil
}

func pullDBFixture(t *testing.T) (Store, PullJob, *pullFixture) {
	t.Helper()
	db := billingDB(t)
	if err := MigratePulls(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	key, manifest := testLedger()
	job := PullJob{Key: key, Generation: 1, IntervalSeconds: 60, Region: "cn-hangzhou", Bucket: "csv-fixture",
		Manifest: manifest, Objects: []PullObject{{Key: "2026-11/filter.csv", Format: pullCSV}}}
	return NewStore(db), job, &pullFixture{raw: partCSV("10002,2026-11,CNY,0.1,0.08"), etag: `"first"`}
}

func requirePuller(t *testing.T, store Store, job PullJob, reader PullReader) Puller {
	t.Helper()
	poller, err := NewPuller(store, job, reader)
	if err != nil {
		t.Fatal(err)
	}
	return poller
}

func preparePullFixture(t *testing.T, puller Puller, claim pullClaim) pulledReport {
	t.Helper()
	observation, err := puller.inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	report, err := puller.download(t.Context(), claim, observation)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func TestBillingPullConcurrentFirstClaim(t *testing.T) {
	store, job, reader := pullDBFixture(t)
	const replicas = 12
	store.db.SetMaxIdleConns(replicas)
	type result struct {
		token string
		err   error
	}
	for _, period := range []string{"2026-07", "2026-08", "2026-09", "2026-10", "2026-11", "2026-12"} {
		job.Period = period
		puller := requirePuller(t, store, job, reader)
		start := make(chan struct{})
		results := make(chan result, replicas)
		for range replicas {
			go func() {
				<-start
				claim, err := puller.claim(t.Context(), false)
				results <- result{token: claim.token, err: err}
			}()
		}
		close(start)
		leases := 0
		var claimedToken string
		for range replicas {
			result := <-results
			if result.err != nil {
				t.Errorf("%s first claim: %v", period, result.err)
			}
			if result.token != "" {
				leases++
				claimedToken = result.token
			}
		}
		if leases != 1 {
			t.Errorf("%s granted %d leases, want 1", period, leases)
		}
		var jobs int
		err := store.db.QueryRowContext(t.Context(), "SELECT count(*) FROM cmp_billing_pull_jobs WHERE period=$1::date", period+"-01").Scan(&jobs)
		if err != nil || jobs != 1 {
			t.Errorf("%s registered %d jobs, want 1: %v", period, jobs, err)
		}
		if claimedToken != "" {
			if _, err := store.db.ExecContext(t.Context(), `UPDATE cmp_billing_pull_jobs
				SET lease_until=clock_timestamp()-interval '1 second' WHERE lease_token=$1::uuid`, claimedToken); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestBillingPullClaimRequiresMatchingJobKey(t *testing.T) {
	store, job, reader := pullDBFixture(t)
	puller := requirePuller(t, store, job, reader)
	if claim, err := puller.claim(t.Context(), false); err != nil || claim.token == "" {
		t.Fatalf("first lease: %+v %v", claim, err)
	}
	puller.job.Period = "2026-12"
	if claim, err := puller.claim(t.Context(), true); !errors.Is(err, identity.ErrForbidden) || claim.token != "" {
		t.Fatalf("mismatched job key was not rejected: %+v %v", claim, err)
	}
}

func TestBillingPullReplicasSerializeAccountAcrossScopes(t *testing.T) {
	store, job, reader := pullDBFixture(t)
	ctx := t.Context()
	native := requirePuller(t, store, job, reader)
	job.Period, job.Source = "2026-12", Focus
	job.Manifest.Columns = nil
	focus := requirePuller(t, store, job, reader)
	type attempt struct {
		puller Puller
		claim  pullClaim
		err    error
	}
	start, results := make(chan struct{}), make(chan attempt, 2)
	for _, puller := range []Puller{native, focus} {
		go func() {
			<-start
			claim, err := puller.claim(ctx, false)
			results <- attempt{puller: puller, claim: claim, err: err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first.claim.token == "" {
		first, second = second, first
	}
	if first.err != nil || first.claim.token == "" || second.claim.token != "" || !errors.Is(second.err, ErrPullAccountBusy) {
		t.Fatalf("expected exactly one active lease, got %t (%v), %t (%v)",
			first.claim.token != "", first.err, second.claim.token != "", second.err)
	}
	if forced, err := second.puller.claim(ctx, true); forced.token != "" || !errors.Is(err, ErrPullAccountBusy) {
		t.Fatalf("manual pull bypassed active account lease: %v", err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO cmp_cloud_accounts
		(tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('tenant','peer','finance','alibaba-ecs','10003','fixture','read_only')`); err != nil {
		t.Fatal(err)
	}
	job.Account = "peer"
	if peer, err := requirePuller(t, store, job, reader).claim(ctx, false); err != nil || peer.token == "" {
		t.Fatalf("a different account could not claim concurrently: %+v %v", peer, err)
	}
	if err := first.puller.releasePull(ctx, first.claim); err != nil {
		t.Fatal(err)
	}
	if replacement, err := second.puller.claim(ctx, false); err != nil || replacement.token == "" {
		t.Fatalf("replacement could not claim after release: %+v %v", replacement, err)
	}
}

func TestBillingPullLeaseAndAccountGeneration(t *testing.T) {
	store, job, reader := pullDBFixture(t)
	ctx := t.Context()
	first := requirePuller(t, store, job, reader)
	claim, err := first.claim(ctx, false)
	if err != nil || claim.token == "" {
		t.Fatalf("first lease: %+v %v", claim, err)
	}
	report := preparePullFixture(t, first, claim)
	active, err := first.claim(ctx, true)
	if err != nil || active.token != "" {
		t.Fatalf("force stole active lease: %+v %v", active, err)
	}
	conflicting := job
	conflicting.IntervalSeconds++
	if _, err := requirePuller(t, store, conflicting, reader).claim(ctx, true); !errors.Is(err, ErrPullProfile) {
		t.Fatalf("conflicting profile shared a generation: %v", err)
	}
	nextProfile := job
	nextProfile.Generation++
	second := requirePuller(t, store, nextProfile, reader)
	replacement, err := second.claim(ctx, false)
	if err != nil || replacement.token == "" || replacement.token == claim.token {
		t.Fatalf("new generation did not fence old lease: %+v %v", replacement, err)
	}
	if _, err := first.publish(ctx, claim, report); !errors.Is(err, ErrPullLease) {
		t.Fatalf("old profile published: %v", err)
	}
	if err := first.releasePull(ctx, claim); err != nil {
		t.Fatalf("release with an obsolete lease: %v", err)
	}
	if active, err := second.claim(ctx, true); err != nil || active.token != "" {
		t.Fatalf("old release cleared the replacement lease: %+v %v", active, err)
	}
	if _, err := first.claim(ctx, true); !errors.Is(err, ErrPullProfile) {
		t.Fatalf("old generation reclaimed: %v", err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE cmp_billing_pull_jobs SET lease_until=clock_timestamp()-interval '1 second'"); err != nil {
		t.Fatal(err)
	}
	if _, err := second.publish(ctx, replacement, report); !errors.Is(err, ErrPullLease) {
		t.Fatalf("expired lease published: %v", err)
	}
	replacement, err = second.claim(ctx, true)
	if err != nil || replacement.token == "" {
		t.Fatalf("expired lease not recovered: %+v %v", replacement, err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1"); err != nil {
		t.Fatal(err)
	}
	if _, err := second.publish(ctx, replacement, report); err == nil {
		t.Fatal("old account binding published")
	}
}

func TestBillingPullStaleAccountCannotSettleSchedule(t *testing.T) {
	store, job, reader := pullDBFixture(t)
	ctx := t.Context()
	reader.raw = partCSV("10002,2026-11,CNY,0.3,0.2", "10002,2026-11,USD,0,0")
	puller := requirePuller(t, store, job, reader)
	published, err := puller.RunOnce(ctx, false)
	if err != nil || published.Outcome != "published" || published.ReportRevision == nil {
		t.Fatalf("initial report: %+v %v", published, err)
	}
	claim, err := puller.claim(ctx, true)
	if err != nil || claim.token == "" {
		t.Fatalf("active claim: %+v %v", claim, err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1"); err != nil {
		t.Fatal(err)
	}
	if _, err := puller.finishWithoutReport(ctx, claim, "unchanged", nil); !errors.Is(err, identity.ErrForbidden) {
		t.Errorf("unchanged result from old credentials: %v", err)
	}
	throttled := &provider.Failure{Kind: provider.Throttled, RetryAfter: time.Hour}
	if _, err := puller.finishWithoutReport(ctx, claim, "throttled", throttled); !errors.Is(err, identity.ErrForbidden) {
		t.Errorf("failure result from old credentials: %v", err)
	}
	var hasCooldown bool
	if err := store.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM cmp_billing_pull_cooldowns)").Scan(&hasCooldown); err != nil || hasCooldown {
		t.Fatalf("stale claim recorded an account cooldown: %t %v", hasCooldown, err)
	}
	if _, err := puller.deferRead(ctx, claim, published.NextAt.Add(time.Hour)); !errors.Is(err, identity.ErrForbidden) {
		t.Errorf("read deferral from old credentials: %v", err)
	}
	status, err := store.PullStatus(ctx, job.Key)
	if err != nil || status.Outcome != "pulling" || status.Failures != 0 || !status.NextAt.Equal(published.NextAt) ||
		status.Observation != published.Observation || status.ReportRevision == nil || *status.ReportRevision != *published.ReportRevision {
		t.Fatalf("stale settlement changed the schedule or published report: %+v %v", status, err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE cmp_billing_pull_jobs SET lease_until=clock_timestamp()-interval '1 second'"); err != nil {
		t.Fatal(err)
	}
	status, err = puller.RunOnce(ctx, true)
	if err != nil || status.Outcome != "unchanged" || status.ReportRevision == nil || *status.ReportRevision != *published.ReportRevision {
		t.Fatalf("current credentials did not recover the expired claim: %+v %v", status, err)
	}
}

type cancelablePullFixture struct {
	*pullFixture
	started chan struct{}
}

func (f cancelablePullFixture) Head(ctx context.Context, _ string, _ string) (provider.ObjectMeta, error) {
	close(f.started)
	<-ctx.Done()
	return provider.ObjectMeta{}, ctx.Err()
}

func TestBillingPullCancellationAllowsImmediateTakeover(t *testing.T) {
	store, job, reader := pullDBFixture(t)
	ctx := t.Context()
	reader.raw = partCSV("10002,2026-11,CNY,0.3,0.2", "10002,2026-11,USD,0,0")
	replacement := requirePuller(t, store, job, reader)
	published, err := replacement.RunOnce(ctx, false)
	if err != nil || published.Outcome != "published" || published.ReportRevision == nil || published.AttemptedAt == nil {
		t.Fatalf("initial report: %+v %v", published, err)
	}
	var due time.Time
	if err := store.db.QueryRowContext(ctx, `UPDATE cmp_billing_pull_jobs
		SET next_at=clock_timestamp()-interval '1 second',failures=2,outcome='transport_failed'
		RETURNING next_at`).Scan(&due); err != nil {
		t.Fatal(err)
	}
	blocked := cancelablePullFixture{pullFixture: reader, started: make(chan struct{})}
	old := requirePuller(t, store, job, blocked)
	attempt, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := old.RunOnce(attempt, false)
		done <- err
	}()
	select {
	case <-blocked.started:
	case err := <-done:
		t.Fatalf("attempt exited before object I/O: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("attempt never reached object storage")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("wrong cancellation result: %v", err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("canceled pull did not exit")
	}
	status, err := store.PullStatus(ctx, job.Key)
	if err != nil || status.Outcome != "transport_failed" || status.Failures != 2 || !status.NextAt.Equal(due) ||
		status.AttemptedAt == nil || !status.AttemptedAt.Equal(*published.AttemptedAt) || status.Observation != published.Observation ||
		status.ReportRevision == nil || *status.ReportRevision != *published.ReportRevision {
		t.Fatalf("cancellation changed the previous outcome, schedule or report: %+v %v", status, err)
	}
	status, err = replacement.RunOnce(ctx, false)
	if err != nil || status.Outcome != "unchanged" || status.ReportRevision == nil || *status.ReportRevision != *published.ReportRevision {
		t.Fatalf("replacement could not immediately run the due pull: %+v %v", status, err)
	}
}

func TestBillingPullRejectsWrongPinnedDigest(t *testing.T) {
	store, job, reader := pullDBFixture(t)
	job.Objects[0].SHA256 = digestOf([]byte("not the expected export"))
	status, err := requirePuller(t, store, job, reader).RunOnce(t.Context(), false)
	if err != nil || status.Outcome != "invalid_export" || status.ReportRevision != nil {
		t.Fatalf("pinned digest mismatch result: %+v %v", status, err)
	}
}

func TestBillingPullReplayRejectsChangedArchiveETag(t *testing.T) {
	store, job, reader := pullDBFixture(t)
	ctx := t.Context()
	reader.raw = partCSV("10002,2026-11,CNY,0.3,0.2", "10002,2026-11,USD,0,0")
	status, err := requirePuller(t, store, job, reader).RunOnce(ctx, false)
	if err != nil || status.Outcome != "published" {
		t.Fatalf("initial pull: %+v %v", status, err)
	}
	job.Generation++
	newer, err := requirePuller(t, store, job, reader).RunOnce(ctx, false)
	if err != nil || newer.Outcome != "replayed" || newer.Observation == status.Observation {
		t.Fatalf("new generation did not produce a distinct observation: %+v %v", newer, err)
	}
	if evidence, err := store.VerifyPulledExportEvidence(ctx, job.Key, status.Observation); err != nil || !evidence.ObservationVerified || evidence.Generation != job.Generation-1 {
		t.Fatalf("old observation no longer verifies after profile change: %+v %v", evidence, err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE cmp_billing_pull_objects SET etag='"changed"' WHERE observation=$1`, status.Observation); err != nil {
		t.Fatal(err)
	}
	if evidence, err := store.VerifyPulledExportEvidence(ctx, job.Key, status.Observation); !errors.Is(err, ErrCorrupt) || evidence.Version != 0 {
		t.Fatalf("replay accepted altered object metadata: %+v %v", evidence, err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE cmp_billing_pull_batches SET profile_raw=NULL WHERE observation=$1`, newer.Observation); err == nil {
		t.Fatal("a verified archive lost its profile without a legacy marker")
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE cmp_billing_pull_batches SET profile_retained=false,profile_raw=NULL WHERE observation=$1`, newer.Observation); err != nil {
		t.Fatal(err)
	}
	if evidence, err := store.VerifyPulledExportEvidence(ctx, job.Key, newer.Observation); err != nil || evidence.ObservationVerified || evidence.Report.Revision != 1 {
		t.Fatalf("legacy archive did not retain its report and evidence status: %+v %v", evidence, err)
	}
}

func TestBillingCloseBindsPulledBytesWithoutCompletionManifest(t *testing.T) {
	store, job, reader := pullDBFixture(t)
	ctx := t.Context()
	job.Objects[0] = PullObject{Key: "bill.csv.gz", Format: pullGzip}
	var encoded bytes.Buffer
	writer := gzip.NewWriter(&encoded)
	if _, err := writer.Write(partCSV("10002,2026-11,CNY,0.3,0.2", "10002,2026-11,USD,0,0")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	reader.raw = encoded.Bytes()
	status, err := requirePuller(t, store, job, reader).RunOnce(ctx, false)
	if err != nil || status.Outcome != "published" {
		t.Fatalf("initial pull: %+v %v", status, err)
	}
	evidence, err := store.VerifyPulledExportEvidence(ctx, job.Key, status.Observation)
	if err != nil {
		t.Fatal(err)
	}
	approvedDigest := digestOf(fmt.Appendf(nil, "plumego-billing-pull-archive-v1\n1\tgzip\t%d\t%s\n", len(reader.raw), digestOf(reader.raw)))
	if evidence.ArchiveSHA256 != approvedDigest {
		t.Fatalf("archive digest mismatch: %s", evidence.ArchiveSHA256)
	}
	approval := CloseManifest{Version: 1, Tenant: job.Tenant, Project: job.Project, Account: job.Account, Period: job.Period,
		Source: job.Source, Provider: job.Manifest.Provider, Revision: evidence.Report.Revision, ReportSHA256: evidence.Report.Digest,
		Totals: []CloseControl{{Currency: "CNY", Billed: "0.3"}, {Currency: "USD", Billed: "0"}}}
	proof := ClosePullEvidence{ObservationSHA256: status.Observation, ArchiveSHA256: approvedDigest}
	approval.PullEvidence = &proof
	if report, err := store.VerifyClose(ctx, approval); err != nil || !report.Passed {
		t.Fatalf("close rejected the approved native archive: %+v %v", report, err)
	}
	alternate := bytes.Clone(reader.raw)
	alternate[9] ^= 1
	if _, err := store.db.ExecContext(ctx, `UPDATE cmp_billing_pull_objects SET raw=$2,digest=$3 WHERE observation=$1`,
		status.Observation, alternate, digestOf(alternate)); err != nil {
		t.Fatal(err)
	}
	modified, err := store.VerifyPulledExportEvidence(ctx, job.Key, status.Observation)
	if err != nil || !modified.ObservationVerified || modified.Report.Digest != evidence.Report.Digest || modified.ArchiveSHA256 == approvedDigest {
		t.Fatalf("alternate compression did not preserve the ledger or change the archive digest: %+v %v", modified, err)
	}
	if report, err := store.VerifyClose(ctx, approval); !errors.Is(err, ErrCorrupt) || report.Passed {
		t.Fatalf("close accepted alternate original bytes: %+v %v", report, err)
	}
}

func TestBillingPullThrottleBlocksOtherPeriods(t *testing.T) {
	store, job, reader := pullDBFixture(t)
	ctx := t.Context()
	reader.err = &provider.Failure{Kind: provider.Throttled, RetryAfter: 5 * time.Minute}
	first := requirePuller(t, store, job, reader)
	status, err := first.RunOnce(ctx, false)
	if err != nil || status.Outcome != "throttled" {
		t.Fatalf("first pull did not record throttling: %+v %v", status, err)
	}
	job.Period = "2026-12"
	second := requirePuller(t, store, job, reader)
	deadline := status.NextAt
	for _, puller := range []Puller{first, second} {
		var cooldown *PullAccountCooldown
		if _, err := puller.RunOnce(ctx, true); !errors.As(err, &cooldown) || cooldown.RetryAt.Before(deadline) {
			t.Fatalf("manual pull bypassed the account retry window: %v", err)
		}
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1"); err != nil {
		t.Fatal(err)
	}
	var cooldown *PullAccountCooldown
	if _, err := second.RunOnce(ctx, false); !errors.As(err, &cooldown) || cooldown.RetryAt.Before(deadline) {
		t.Fatalf("another period bypassed the account retry window after rotation: %v", err)
	}
	if _, err := store.PullStatus(ctx, job.Key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deferred period unexpectedly started: %v", err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO cmp_cloud_accounts
		(tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('tenant','peer','finance','alibaba-ecs','10003','fixture','read_only')`); err != nil {
		t.Fatal(err)
	}
	job.Account = "peer"
	if peer, err := requirePuller(t, store, job, reader).claim(ctx, false); err != nil || peer.token == "" {
		t.Fatalf("another account could not claim during cooldown: %+v %v", peer, err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE cmp_billing_pull_cooldowns SET retry_at=clock_timestamp()-interval '1 second'"); err != nil {
		t.Fatal(err)
	}
	reader.err = &provider.Failure{Kind: provider.Throttled}
	status, err = second.RunOnce(ctx, false)
	if err != nil || status.Outcome != "throttled" || status.Failures != 1 {
		t.Fatalf("period did not resume when the cooldown expired: %+v %v", status, err)
	}
	if _, err := second.RunOnce(ctx, true); !errors.As(err, &cooldown) || cooldown.RetryAt.Before(time.Now().Add(13*time.Second)) ||
		cooldown.RetryAt.After(time.Now().Add(16*time.Second)) {
		t.Fatalf("throttle without a Retry-After header did not apply the default delay: %v", err)
	}
}

func TestBillingPullRollbackBackoffAndManualReportFence(t *testing.T) {
	store, job, reader := pullDBFixture(t)
	ctx := t.Context()
	poller := requirePuller(t, store, job, reader)
	exec := func(query string) {
		t.Helper()
		if _, err := store.db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec("ALTER TABLE cmp_billing_pull_objects ADD CONSTRAINT fixture_reject_archive CHECK (false) NOT VALID")
	status, err := poller.RunOnce(ctx, false)
	if err != nil || status.Outcome != "storage_failed" || status.ReportRevision != nil {
		t.Fatalf("archive failure status %+v: %v", status, err)
	}
	var count int
	if err := store.db.QueryRowContext(ctx, "SELECT count(*) FROM cmp_billing_reports").Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial report leaked: %d %v", count, err)
	}
	exec("ALTER TABLE cmp_billing_pull_objects DROP CONSTRAINT fixture_reject_archive")
	before := reader.reads
	status, err = poller.RunOnce(ctx, false)
	if err != nil || status.Outcome != "storage_failed" || reader.reads != before {
		t.Fatal("scheduled worker ignored backoff")
	}
	reader.err = &provider.Failure{Kind: provider.Throttled, RetryAfter: 5 * time.Minute}
	status, err = poller.RunOnce(ctx, true)
	if err != nil || status.Outcome != "throttled" || status.NextAt.Before(time.Now().Add(4*time.Minute)) {
		t.Fatalf("Retry-After not respected: %+v %v", status, err)
	}
	exec("UPDATE cmp_billing_pull_cooldowns SET retry_at=clock_timestamp()-interval '1 second'")
	reader.err = nil
	claim, err := poller.claim(ctx, true)
	if err != nil || claim.token == "" {
		t.Fatalf("no lease: %+v %v", claim, err)
	}
	report := preparePullFixture(t, poller, claim)
	if _, err := store.Import(ctx, job.Key, job.Manifest, 0, [][]byte{partCSV("10002,2026-11,CNY,2,1")}); err != nil {
		t.Fatal(err)
	}
	if _, err := poller.publish(ctx, claim, report); !errors.Is(err, ErrConflict) {
		t.Fatalf("remote pull replaced concurrently imported report: %v", err)
	}
}

func TestBillingPullArchiveRequiresCompleteAndBoundedParts(t *testing.T) {
	var raw bytes.Buffer
	zipWriter := zip.NewWriter(&raw)
	for _, name := range []string{"bill.csv", "bill.csv"} {
		file, err := zipWriter.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte("body")); err != nil {
			t.Fatal(err)
		}
	}
	if err := zipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	var bill expandedBill
	if err := bill.appendObject(t.Context(), pulledObject{PullObject: PullObject{Format: pullZIP, Entries: []string{"bill.csv"}}, raw: raw.Bytes()}); !errors.Is(err, ErrPullArchive) {
		t.Fatalf("duplicate ZIP entries accepted: %v", err)
	}
	raw.Reset()
	gzipWriter := gzip.NewWriter(&raw)
	if _, err := gzipWriter.Write([]byte("body")); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	bill.bytes = MaxTotalBytes - 3
	if err := bill.appendObject(t.Context(), pulledObject{PullObject: PullObject{Format: pullGzip}, raw: raw.Bytes()}); !errors.Is(err, provider.ErrObjectSize) {
		t.Fatalf("decompressed bytes exceed cumulative bound: %v", err)
	}
	bill = expandedBill{}
	data := append(raw.Bytes(), 0)
	if err := bill.appendObject(t.Context(), pulledObject{PullObject: PullObject{Format: pullGzip}, raw: data}); !errors.Is(err, ErrPullArchive) {
		t.Fatalf("trailing gzip bytes accepted: %v", err)
	}
}
