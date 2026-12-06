package commands

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestReleaseBucketSettingEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, vendor, action, issue string
		absent, noObservation       bool
		edit                        func(*operationReleaseCase, *operations.BucketSettingEvidenceReport)
	}{
		{name: "cos-versioning", vendor: provider.TencentCVM},
		{name: "oss-encryption", vendor: provider.AlibabaECS, action: "enable-bucket-encryption"},
		{name: "obs-access-block", vendor: provider.HuaweiECS, action: "enable-bucket-public-access-block", absent: true},
		{name: "required-contract", issue: "policy", edit: func(c *operationReleaseCase, _ *operations.BucketSettingEvidenceReport) { c.BucketSetting = nil }},
		{name: "unsupported-vendor", vendor: provider.TencentCVM, action: "enable-bucket-public-access-block", issue: "policy"},
		{name: "recreated-bucket", issue: "bucket_setting_evidence_target_mismatch", edit: func(_ *operationReleaseCase, r *operations.BucketSettingEvidenceReport) {
			r.AssetID = "bucket-fixture@2026-01-02T00:00:00Z"
		}},
		{name: "wrong-region", issue: "bucket_setting_evidence_target_mismatch", edit: func(_ *operationReleaseCase, r *operations.BucketSettingEvidenceReport) {
			r.Intent.Location = "other-region"
		}},
		{name: "wrong-credential", issue: "bucket_setting_evidence_target_mismatch", edit: func(_ *operationReleaseCase, r *operations.BucketSettingEvidenceReport) {
			r.Intent.CredentialRevision++
		}},
		{name: "wrong-ownership", issue: "bucket_setting_intent_mismatch", edit: func(c *operationReleaseCase, _ *operations.BucketSettingEvidenceReport) {
			c.BucketSetting.OwnershipRevision++
		}},
		{name: "wrong-protocol", issue: "bucket_setting_version_unverified", edit: func(_ *operationReleaseCase, r *operations.BucketSettingEvidenceReport) {
			r.ProviderAPIVersion = "cos-xml"
		}},
		{name: "early-readback", issue: "bucket_setting_evidence_window_unverified", edit: func(_ *operationReleaseCase, r *operations.BucketSettingEvidenceReport) {
			r.StartedAt = r.Lifecycle.Dispatch.RecordedAt
		}},
		{name: "wrong-receipt", issue: "bucket_setting_receipt_unverified", edit: func(_ *operationReleaseCase, r *operations.BucketSettingEvidenceReport) {
			r.ReceiptSHA256 = strings.Repeat("b", 64)
		}},
		{name: "missing-observation-event", noObservation: true, issue: "bucket_setting_lifecycle_unverified"},
		{name: "wrong-state", issue: "bucket_setting_readback_unverified", edit: func(_ *operationReleaseCase, r *operations.BucketSettingEvidenceReport) {
			r.ObservedState = r.Intent.Current
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, proof, op, events := bucketSettingReleaseFixture(t, tc.vendor, tc.action, tc.absent)
			if tc.edit != nil {
				tc.edit(&f.policy.Cases[0], &proof)
			}
			if tc.noObservation {
				events = slices.Delete(events, 3, 4)
			}
			raw := marshalReleasePreflightFixture(t, proof)
			f.records[0].RawResult = releaseArtifact{Path: "bucket-readback.json", SHA256: releaseSHA256(raw)}
			writeReleaseFixture(t, f.root, f.records[0].RawResult.Path, raw)
			server := serveReleaseFixture(t, f, func(r *http.Request, data any) (int, any) {
				if actual, ok := data.(operations.Operation); ok {
					actual.ResourceKind, actual.OutcomeReason = provider.ObjectBucket, op.OutcomeReason
					actual.BucketSettingBinding, actual.BucketVersioningIntent = op.BucketSettingBinding, op.BucketVersioningIntent
					actual.BucketEncryptionIntent, actual.BucketPublicAccessBlockIntent = op.BucketEncryptionIntent, op.BucketPublicAccessBlockIntent
					return http.StatusOK, actual
				}
				if strings.HasSuffix(r.URL.Path, "/events") {
					return http.StatusOK, operations.EventPage{Events: events, NextAfter: proof.Lifecycle.Complete.Sequence}
				}
				return http.StatusOK, data
			})
			report, err := f.run(t, server, nil, nil)
			if tc.issue == "" {
				if err != nil || !report.Passed {
					t.Fatalf("签名对象桶证据未通过，报告=%+v，错误=%v", report, err)
				}
			} else if err == nil || report.Passed || (tc.issue != "policy" && (len(report.Cases) != 1 || !slices.Contains(report.Cases[0].Issues, tc.issue))) {
				t.Fatalf("没有拒绝 %q，报告=%+v，错误=%v", tc.issue, report, err)
			}
		})
	}
}

func bucketSettingReleaseFixture(t *testing.T, vendor, action string, absent bool) (releaseGateFixture, operations.BucketSettingEvidenceReport, operations.Operation, []operations.OperationEvent) {
	t.Helper()
	if vendor == "" {
		vendor = provider.AlibabaECS
	}
	if action == "" {
		action = "set-bucket-versioning"
	}
	f := newReleaseGateFixture(t)
	f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
	f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
	f.policy.Cases, f.records = f.policy.Cases[:1], f.records[:1]
	c, entry := &f.policy.Cases[0], &f.records[0]
	c.Provider, c.Region, c.Action, c.ProviderAPIVersion = vendor, provider.ObjectBucketGlobalScope, action, operations.BucketSettingEvidenceProtocol(vendor)
	const asset, location = "bucket-fixture@2026-01-01T00:00:00Z", "test-region"
	c.Target = &releaseOperationTarget{AssetID: asset, ResourceKind: provider.ObjectBucket}
	op := operations.Operation{Action: action, OutcomeReason: operations.BucketSettingObservedReason(action),
		BucketSettingBinding: &operations.BucketSettingBinding{OwnershipRevision: 5, CredentialRevision: 2}}
	switch action {
	case "set-bucket-versioning":
		op.BucketVersioningIntent = &operations.BucketVersioningView{Location: location, Current: provider.BucketVersioningDisabled, Target: provider.BucketVersioningEnabled}
	case "enable-bucket-encryption":
		op.BucketEncryptionIntent = &operations.BucketEncryptionView{Location: location, Current: provider.BucketEncryptionUnconfigured, Target: provider.BucketEncryptionAES256}
	case "enable-bucket-public-access-block":
		op.BucketPublicAccessBlockIntent = &operations.BucketPublicAccessBlockView{Location: location, Current: provider.BucketPublicAccessBlockDisabled, Target: provider.BucketPublicAccessBlockEnabled}
	}
	intent := op.BucketSettingEvidenceIntent()
	c.BucketSetting = &releaseBucketSettingCase{BucketSettingEvidenceIntent: intent, Receipt: "native"}
	entry.AssetID, entry.ProviderAPIVersion, entry.ProviderRequestID = asset, c.ProviderAPIVersion, "bucket-fixture-receipt"
	var receipt string
	if absent {
		entry.ProviderRequestID, c.BucketSetting.Receipt = "", "absent"
	} else {
		receipt = releaseSHA256([]byte(entry.ProviderRequestID))
	}
	created, completed := f.policy.From.Add(time.Minute), f.policy.From.Add(2*time.Minute)
	events := []operations.OperationEvent{
		{Sequence: 10, Status: "awaiting_approval", RecordedAt: created},
		{Sequence: 11, Status: "queued", RecordedAt: created.Add(time.Second)},
		{Sequence: 12, Status: "applying", RecordedAt: created.Add(2 * time.Second), DispatchWorkerRevision: f.policy.Revision},
		{Sequence: 13, Status: "observing", RecordedAt: created.Add(3 * time.Second)},
		{Sequence: 14, Status: "succeeded", RecordedAt: completed},
	}
	for i := range events {
		events[i].CursorFingerprint = events[i].CursorFingerprintFor(entry.Operation)
	}
	return f, operations.BucketSettingEvidenceReport{Version: operations.BucketSettingEvidenceVersion, Tenant: f.policy.Tenant, Project: f.policy.Project,
		Operation: entry.Operation, Action: action, Provider: vendor, ProviderAPIVersion: c.ProviderAPIVersion, Account: c.Account,
		AssetID: asset, Intent: intent, ReceiptSHA256: receipt, BuildRevision: f.policy.Revision,
		Lifecycle: operations.OperationEvidenceLifecycle{Approval: events[1], Dispatch: events[2], Complete: events[4]},
		StartedAt: completed.Add(time.Second), CheckedAt: completed.Add(2 * time.Second), ObservedState: intent.Target, Passed: true}, op, events
}
