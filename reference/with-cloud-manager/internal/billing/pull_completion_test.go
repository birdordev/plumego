package billing

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"with-cloud-manager/internal/provider"
)

type completionFixture struct {
	objects map[string]*pullFixture
	marker  string
	replace bool
}

func (f *completionFixture) Head(ctx context.Context, key, match string) (provider.ObjectMeta, error) {
	if f.replace && key == f.marker && match != "" {
		return provider.ObjectMeta{}, provider.ErrObjectChanged
	}
	object := f.objects[key]
	if object == nil {
		return provider.ObjectMeta{}, &provider.Failure{Kind: provider.Absent}
	}
	return object.Head(ctx, key, match)
}

func (f *completionFixture) Read(ctx context.Context, key string, meta provider.ObjectMeta, limit int64) ([]byte, error) {
	object := f.objects[key]
	if object == nil {
		return nil, &provider.Failure{Kind: provider.Absent}
	}
	if meta.Bytes > limit {
		return nil, provider.ErrObjectSize
	}
	return object.Read(ctx, key, meta, limit)
}

func TestBillingPullCompletionPreventsMixedVersions(t *testing.T) {
	store, job, _ := pullDBFixture(t)
	ctx := t.Context()
	const first, second, marker = "2026-11/part first.csv", "2026-11/part second.csv", "2026-11/SHA256SUMS"
	job.CompletionManifest = marker
	job.Objects = []PullObject{{Key: first, Format: pullCSV}, {Key: second, Format: pullCSV}}
	job.Manifest.ExpectedBilled = nil

	oldFirst, oldSecond := partCSV("10002,2026-11,CNY,0.1,0.08"), partCSV("10002,2026-11,CNY,0.2,0.18")
	newFirst, newSecond := partCSV("10002,2026-11,CNY,0.4,0.35"), partCSV("10002,2026-11,CNY,0.3,0.25")
	if digestOf(newFirst) <= digestOf(newSecond) {
		t.Fatal("fixture object order must differ from ledger digest order")
	}
	batch := func(one, two []byte) []byte {
		return []byte(digestOf(one) + "  " + first + "\n" + digestOf(two) + " *" + second + "\n")
	}
	oldMarker, newMarker := batch(oldFirst, oldSecond), batch(newFirst, newSecond)
	f := &completionFixture{marker: marker, objects: map[string]*pullFixture{
		first: {raw: oldFirst, etag: `"first-one"`}, second: {raw: oldSecond, etag: `"second-one"`},
		marker: {raw: oldMarker, etag: `"complete-one"`},
	}}
	poller := requirePuller(t, store, job, f)
	run := func(want string, revision int64) PullStatus {
		t.Helper()
		status, err := poller.RunOnce(ctx, true)
		if err != nil || status.Outcome != want || status.ReportRevision == nil || *status.ReportRevision != revision {
			t.Fatalf("expected %s for revision %d, got %+v: %v", want, revision, status, err)
		}
		return status
	}
	initial := run("published", 1)
	currentMustStay := func(want string) {
		t.Helper()
		if run(want, 1).Observation != initial.Observation {
			t.Fatal("an incomplete batch advanced the observation")
		}
		report, err := store.Verify(ctx, job.Key, 1)
		if err != nil || !report.Current || len(report.Totals) != 1 || report.Totals[0].Billed != "0.300000000000" {
			t.Fatalf("the approved ledger changed: %+v %v", report, err)
		}
	}
	f.objects[marker] = &pullFixture{raw: []byte(digestOf(oldFirst) + "  " + first + "\n"), etag: `"incomplete"`}
	currentMustStay("invalid_export")
	f.objects[marker] = &pullFixture{raw: oldMarker, etag: `"complete-one"`}
	f.objects[first] = &pullFixture{raw: newFirst, etag: `"first-two"`}
	currentMustStay("object_changed")
	f.objects[marker] = &pullFixture{raw: newMarker, etag: `"complete-two"`}
	currentMustStay("object_changed")
	f.objects[second] = &pullFixture{raw: newSecond, etag: `"second-two"`}
	f.replace = true
	currentMustStay("object_changed")
	f.replace = false
	final := run("published", 2)
	if final.Observation == initial.Observation {
		t.Fatal("complete revision reused the old observation")
	}
	downloads := f.objects[marker].reads
	run("unchanged", 2)
	if f.objects[marker].reads != downloads {
		t.Fatal("metadata-only poll downloaded the marker")
	}
	raw, err := store.PulledObject(ctx, job.Key, final.Observation, 0)
	if err != nil || !bytes.Equal(raw, newMarker) {
		t.Fatalf("original completion manifest unavailable: %v", err)
	}
	replayed, err := store.VerifyPulledExport(ctx, job.Key, final.Observation)
	if err != nil || !replayed.Current || len(replayed.Totals) != 1 || replayed.Totals[0].Billed != "0.700000000000" {
		t.Fatalf("complete batch did not replay: %+v %v", replayed, err)
	}
	evidence, err := store.VerifyPulledExportEvidence(ctx, job.Key, final.Observation)
	if err != nil || evidence.Version != 1 || !evidence.ObservationVerified || evidence.Tenant != job.Tenant || evidence.Project != job.Project ||
		evidence.ObservationSHA256 != final.Observation || evidence.Generation != job.Generation || evidence.ArchivedAt.IsZero() ||
		evidence.VerifiedAt.IsZero() || evidence.VerifiedAt.Before(evidence.ArchivedAt) || evidence.RevisionText != "2" ||
		evidence.Report.Digest != replayed.Digest || evidence.Report.Revision != 2 || !evidence.Report.Current ||
		!slices.Equal(evidence.Objects, []PullArchiveObject{
			{Number: 0, Format: "sha256sums", Bytes: len(newMarker), SHA256: digestOf(newMarker)},
			{Number: 1, Format: pullCSV, Bytes: len(newFirst), SHA256: digestOf(newFirst)},
			{Number: 2, Format: pullCSV, Bytes: len(newSecond), SHA256: digestOf(newSecond)},
		}) {
		t.Fatalf("verified evidence did not cover the full batch: %+v %v", evidence, err)
	}
	proof := ClosePullEvidence{ObservationSHA256: final.Observation, CompletionSHA256: digestOf(newMarker)}
	effective := "0.60"
	approval := CloseManifest{Version: 1, Tenant: job.Tenant, Project: job.Project, Account: job.Account, Period: job.Period,
		Source: job.Source, Provider: job.Manifest.Provider, Revision: 2, ReportSHA256: replayed.Digest,
		PullEvidence: &proof, Totals: []CloseControl{{Currency: "CNY", Billed: "0.7", Effective: &effective}}}
	closed, err := store.VerifyClose(ctx, approval)
	if err != nil || !closed.Passed || closed.VerifiedPullEvidence == nil || *closed.VerifiedPullEvidence != proof {
		t.Fatalf("account close did not bind current pull evidence: %+v %v", closed, err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE cmp_billing_pull_batches SET completion_etag='"substituted"' WHERE observation=$1`, final.Observation); err != nil {
		t.Fatal(err)
	}
	if _, err := store.VerifyClose(ctx, approval); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("close accepted altered completion metadata: %v", err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE cmp_billing_pull_batches SET completion_etag='"complete-two"' WHERE observation=$1`, final.Observation); err != nil {
		t.Fatal(err)
	}
	stale := approval
	stale.PullEvidence = &ClosePullEvidence{ObservationSHA256: initial.Observation, CompletionSHA256: digestOf(oldMarker)}
	if _, err := store.VerifyClose(ctx, stale); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("close accepted proof for a superseded report: %v", err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE cmp_billing_pull_batches SET completion_raw=$2,completion_sha256=$3 WHERE observation=$1`,
		final.Observation, oldMarker, digestOf(oldMarker)); err != nil {
		t.Fatal(err)
	}
	if evidence, err := store.VerifyPulledExportEvidence(ctx, job.Key, final.Observation); !errors.Is(err, ErrCorrupt) || evidence.Version != 0 {
		t.Fatalf("replay issued evidence with a substituted valid completion manifest: %+v %v", evidence, err)
	}
	if _, err := store.VerifyClose(ctx, approval); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("close accepted a substituted completion manifest: %v", err)
	}
	for _, contents := range [][]byte{oldFirst, newSecond} {
		alternate := batch(contents, newSecond)
		if _, err := store.db.ExecContext(ctx, `UPDATE cmp_billing_pull_batches SET completion_raw=$2,completion_sha256=$3 WHERE observation=$1`,
			final.Observation, alternate, digestOf(alternate)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.ExecContext(ctx, `UPDATE cmp_billing_pull_objects SET raw=$2,digest=$3 WHERE (observation,object_no)=($1,1)`,
			final.Observation, contents, digestOf(contents)); err != nil {
			t.Fatal(err)
		}
		approval.PullEvidence = &ClosePullEvidence{ObservationSHA256: final.Observation, CompletionSHA256: digestOf(alternate)}
		if _, err := store.VerifyClose(ctx, approval); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("close accepted matching raw evidence for a different ledger: %v", err)
		}
	}
	if _, err := store.db.ExecContext(ctx, `DELETE FROM cmp_billing_pull_objects WHERE (observation,object_no)=($1,2)`, final.Observation); err != nil {
		t.Fatal(err)
	}
	if _, err := store.VerifyClose(ctx, approval); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("close accepted an incomplete archive: %v", err)
	}
}

func TestParseCompletionManifestRejectsAmbiguousEntries(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, wrong := range []string{
		"", digest + "  ../bill.csv\n", digest + "  bill.csv\n" + digest + " *bill.csv\n",
		digest + " bill.csv\n", digest + "  bill.csv\n\n", strings.Repeat("x", maxCompletionBytes+1),
	} {
		if _, err := parseCompletionManifest([]byte(wrong)); !errors.Is(err, ErrPullArchive) {
			t.Fatal("an invalid checksum list was accepted")
		}
	}
	if got, err := parseCompletionManifest([]byte(digest + "  exports/file with space.csv\r\n")); err != nil ||
		got["exports/file with space.csv"] != digest {
		t.Fatalf("valid checksum list rejected: %v", err)
	}
}
