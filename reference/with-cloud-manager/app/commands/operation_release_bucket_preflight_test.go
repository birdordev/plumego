package commands

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceOperationReleaseVerifiesBucketPreflightBlock(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		replication bool
		edit        func(*operationReleaseCase, *operations.Operation, []operations.OperationEvent, *operations.OperationEvent)
	}{
		{name: "approved-retention-block"},
		{name: "approved-replication-block", replication: true},
		{name: "retention-cannot-prove-replication", replication: true, issue: "bucket_replication_block_reason_unverified", edit: func(_ *operationReleaseCase, op *operations.Operation, _ []operations.OperationEvent, _ *operations.OperationEvent) {
			op.OutcomeReason = operations.BucketVersioningRetentionProtected
		}},
		{name: "conflicting-protection-requirements", replication: true, issue: "policy", edit: func(c *operationReleaseCase, _ *operations.Operation, _ []operations.OperationEvent, _ *operations.OperationEvent) {
			c.BucketSetting.RequireRetentionBlock = true
		}},
		{name: "unrelated-failure", issue: "bucket_retention_block_reason_unverified", edit: func(_ *operationReleaseCase, op *operations.Operation, _ []operations.OperationEvent, _ *operations.OperationEvent) {
			op.OutcomeReason = "bucket_versioning_preflight_unavailable"
		}},
		{name: "missing-approval", issue: "bucket_retention_approval_unverified", edit: func(_ *operationReleaseCase, _ *operations.Operation, events []operations.OperationEvent, _ *operations.OperationEvent) {
			events[0].Status = "queued"
		}},
		{name: "missing-preflight-evidence", issue: "bucket_retention_preflight_event_unverified", edit: func(_ *operationReleaseCase, _ *operations.Operation, events []operations.OperationEvent, _ *operations.OperationEvent) {
			events[2].PreflightEvidence = nil
		}},
		{name: "old-worker", issue: "bucket_retention_worker_revision_unverified", edit: func(_ *operationReleaseCase, _ *operations.Operation, events []operations.OperationEvent, _ *operations.OperationEvent) {
			events[2].PreflightEvidence.WorkerRevision = strings.Repeat("b", 40)
		}},
		{name: "unexpected-dispatch", issue: "unexpected_operation_dispatch", edit: func(_ *operationReleaseCase, _ *operations.Operation, events []operations.OperationEvent, _ *operations.OperationEvent) {
			events[1].Status = "applying"
		}},
		{name: "stale-binding", issue: "bucket_setting_intent_mismatch", edit: func(c *operationReleaseCase, _ *operations.Operation, _ []operations.OperationEvent, _ *operations.OperationEvent) {
			c.BucketSetting.CredentialRevision++
		}},
		{name: "wrong-archive", issue: "bucket_retention_artifact_unverified", edit: func(_ *operationReleaseCase, _ *operations.Operation, _ []operations.OperationEvent, event *operations.OperationEvent) {
			event.CursorFingerprint = event.CursorFingerprintFor("unrelated-operation")
		}},
		{name: "permits-dispatch", issue: "policy", edit: func(c *operationReleaseCase, _ *operations.Operation, _ []operations.OperationEvent, _ *operations.OperationEvent) {
			c.ExpectNoDispatch = false
		}},
		{name: "does-not-suspend", issue: "policy", edit: func(c *operationReleaseCase, _ *operations.Operation, _ []operations.OperationEvent, _ *operations.OperationEvent) {
			c.BucketSetting.Current, c.BucketSetting.Target = string(provider.BucketVersioningDisabled), string(provider.BucketVersioningEnabled)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, success, successOp, successEvents := bucketSettingReleaseFixture(t, provider.TencentCVM, "set-bucket-versioning", true)
			positive := marshalReleasePreflightFixture(t, success)
			f.records[0].RawResult.SHA256 = releaseSHA256(positive)
			writeReleaseFixture(t, f.root, f.records[0].RawResult.Path, positive)
			f.policy.Cases = append(f.policy.Cases, f.policy.Cases[0])
			f.records = append(f.records, f.records[0])
			c, entry := &f.policy.Cases[1], &f.records[1]
			setting := *c.BucketSetting
			c.BucketSetting = &setting
			c.Name, entry.Name, entry.Operation, entry.RawResult.Path = "preflight-block", "preflight-block", "op-preflight-block", "preflight-block.json"
			c.ExpectedStatus, c.ExpectNoDispatch = "failed", true
			op := successOp
			op.BucketVersioningIntent = &operations.BucketVersioningView{Location: setting.Location, Current: provider.BucketVersioningEnabled, Target: provider.BucketVersioningSuspended}
			c.BucketSetting.BucketSettingEvidenceIntent = op.BucketSettingEvidenceIntent()
			c.BucketSetting.RequireRetentionBlock = !tc.replication
			c.BucketSetting.RequireReplicationBlock = tc.replication
			op.OutcomeReason, _ = c.BucketSetting.preflightRejection()
			events := []operations.OperationEvent{successEvents[0], successEvents[1], successEvents[4]}
			terminal := &events[2]
			terminal.Status = "failed"
			terminal.PreflightEvidence = &operations.OperationEventPreflightEvidence{OutcomeReason: op.OutcomeReason, WorkerRevision: f.policy.Revision}
			terminal.CursorFingerprint = terminal.CursorFingerprintFor(entry.Operation)
			archived := *terminal
			archived.PreflightEvidence = new(*terminal.PreflightEvidence)
			if tc.edit != nil {
				tc.edit(c, &op, events, &archived)
			}
			for i := range events {
				events[i].CursorFingerprint = events[i].CursorFingerprintFor(entry.Operation)
			}
			raw := marshalReleasePreflightFixture(t, archived)
			entry.RawResult.SHA256 = releaseSHA256(raw)
			writeReleaseFixture(t, f.root, entry.RawResult.Path, raw)
			server := serveReleaseFixture(t, f, func(request *http.Request, data any) (int, any) {
				switch value := data.(type) {
				case operations.Operation:
					selected := successOp
					if value.ID == entry.Operation {
						selected = op
					}
					value.ResourceKind, value.OutcomeReason = provider.ObjectBucket, selected.OutcomeReason
					value.BucketSettingBinding, value.BucketVersioningIntent = selected.BucketSettingBinding, selected.BucketVersioningIntent
					return http.StatusOK, value
				case operations.EventPage:
					if strings.HasSuffix(request.URL.Path, "/"+entry.Operation+"/events") {
						return http.StatusOK, operations.EventPage{Events: events, NextAfter: terminal.Sequence}
					}
					return http.StatusOK, operations.EventPage{Events: successEvents, NextAfter: success.Lifecycle.Complete.Sequence}
				default:
					return http.StatusOK, data
				}
			})
			report, err := f.run(t, server, nil, nil)
			if tc.issue == "policy" {
				if err == nil || report.Version != 0 {
					t.Fatalf("放量门禁接受了无效的版本控制保护策略，报告=%+v，错误=%v", report, err)
				}
				return
			}
			wantPass := tc.issue == ""
			if (err == nil) != wantPass || report.Passed != wantPass || len(report.Cases) != 2 || !report.Cases[0].Passed ||
				(!wantPass && !slices.Contains(report.Cases[1].Issues, tc.issue)) {
				t.Fatalf("版本控制保护签验期望 %q，报告=%+v，错误=%v", tc.issue, report, err)
			}
		})
	}
}
