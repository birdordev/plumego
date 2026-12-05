package commands

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceOperationReleaseBindsCronJobSuspensionPair(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		change      func(pause, resume *operations.CronJobSuspensionEvidenceReport)
		mutate      func(*releaseGateFixture)
	}{
		{name: "same-target-sequence"},
		{name: "premature-resume", issue: "cronjob_resume_order_unverified", change: func(pause, resume *operations.CronJobSuspensionEvidenceReport) {
			resume.Lifecycle.Approval.RecordedAt = pause.CheckedAt
		}},
		{name: "out-of-order-approval", issue: "cronjob_resume_order_unverified", change: func(pause, resume *operations.CronJobSuspensionEvidenceReport) {
			resume.Lifecycle.Approval.Sequence = pause.Lifecycle.Complete.Sequence
		}},
		{name: "snapshot-reused", issue: "cronjob_resume_admission_unverified", change: func(pause, resume *operations.CronJobSuspensionEvidenceReport) {
			resume.Intent.Snapshot = pause.Intent.Snapshot
		}},
		{name: "credential-rotated", issue: "cronjob_resume_admission_unverified", change: func(_, resume *operations.CronJobSuspensionEvidenceReport) {
			resume.Intent.CredentialRevision++
		}},
		{name: "ownership-changed", issue: "cronjob_resume_admission_unverified", change: func(_, resume *operations.CronJobSuspensionEvidenceReport) {
			resume.Intent.OwnershipRevision++
		}},
		{name: "intervening-generation", issue: "cronjob_resume_generation_unverified", change: func(_, resume *operations.CronJobSuspensionEvidenceReport) {
			resume.Intent.Generation++
			resume.Observation.Generation++
		}},
		{name: "resume-artifact-invalid", issue: "cronjob_resume_cases_unverified", mutate: func(f *releaseGateFixture) {
			f.records[1].CronJobSuspension.SHA256 = strings.Repeat("a", 64)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, pause, resume := cronJobSuspensionPairFixture(t)
			if tc.change != nil {
				tc.change(&pause, &resume)
			}
			for i, report := range []*operations.CronJobSuspensionEvidenceReport{&pause, &resume} {
				writeCronJobSuspensionPairEvidence(t, &f, i, report)
			}
			if tc.mutate != nil {
				tc.mutate(&f)
			}
			server := serveCronJobSuspensionPairFixture(t, f, pause, resume)
			result, err := f.run(t, server, nil, nil)
			if len(result.Cases) != 2 || result.Cases[0].CronJobResume == nil {
				t.Fatalf("missing pair result: %+v %v", result, err)
			}
			pair := result.Cases[0].CronJobResume
			if pair.Pair != "nightly-round-trip" || pair.Case != "resume" || pair.Operation != resume.Operation || pair.Issue != tc.issue {
				t.Fatalf("unexpected pair result: %+v", pair)
			}
			wantPass := tc.issue == ""
			if (err == nil) != wantPass || result.Passed != wantPass || pair.Passed != wantPass || result.Cases[0].Passed != wantPass {
				t.Fatalf("unexpected gate result: %+v %v", result, err)
			}
			if tc.mutate == nil && (!result.Cases[0].CronJobSuspension.Passed || !result.Cases[1].Passed) {
				t.Fatal("expected two individually verified evidence reports")
			}
		})
	}
}

func TestPrepareReleaseEvidenceBindsCronJobSuspensionPair(t *testing.T) {
	for _, name := range []string{"valid", "generations-do-not-connect"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, pause, resume := cronJobSuspensionPairFixture(t)
			if name != "valid" {
				resume.Intent.Generation++
				resume.Observation.Generation++
			}
			writeCronJobSuspensionPairEvidence(t, &f, 0, &pause)
			writeCronJobSuspensionPairEvidence(t, &f, 1, &resume)
			server := serveCronJobSuspensionPairFixture(t, f, pause, resume)
			key, policyPath, _ := prepareReleaseFixturePolicy(t, instanceLifecycleFixture{releaseGateFixture: f}, server)
			selection := releaseLifecycleSelection(f.records)
			for i := range selection.Cases {
				file := *selection.Cases[i].CronJobSuspension
				file.SHA256 = ""
				selection.Cases[i].CronJobSuspension = &file
			}
			var draft bytes.Buffer
			err := runReleaseSelection(t, server, f.root, policyPath, selection, &draft)
			if name != "valid" {
				if err == nil || !strings.Contains(err.Error(), "cronjob_resume_generation_unverified") || draft.Len() != 0 {
					t.Fatalf("unrelated evidence was prepared for signing: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			signature := ed25519.Sign(key, draft.Bytes())
			args := []string{"verify-release", "lab", "compute", "--policy", policyPath, "--artifacts", f.root,
				"--signature", writeReleaseFixture(t, t.TempDir(), "signature", signature)}
			var output bytes.Buffer
			if err := RunOperationsClient(t.Context(), args, server.URL+"/prefix", releaseFixtureToken, &draft, &output, server.Client().Transport); err != nil {
				t.Fatal(err)
			}
			var verified operationReleaseReport
			if err := json.Unmarshal(output.Bytes(), &verified); err != nil || !verified.Passed || len(verified.Cases) != 2 ||
				verified.Cases[0].CronJobResume == nil || !verified.Cases[0].CronJobResume.Passed {
				t.Fatalf("signed draft did not pass verification: %v", err)
			}
		})
	}
}

func TestCronJobSuspensionPairPolicy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*operationReleasePolicy)
		valid  bool
	}{
		{name: "matched", valid: true},
		{name: "legacy-individual-verification", valid: true, change: func(p *operationReleasePolicy) { p.CronJobSuspensionPairs = nil }},
		{name: "different-account", change: func(p *operationReleasePolicy) { p.Cases[1].Account = "other-account" }},
		{name: "different-region", change: func(p *operationReleasePolicy) { p.Cases[1].Region = "other-region" }},
		{name: "different-version", change: func(p *operationReleasePolicy) { p.Cases[1].ProviderAPIVersion = "v1.32.4+k3s1" }},
		{name: "different-cluster", change: func(p *operationReleasePolicy) { p.Cases[1].CronJobSuspension.ClusterID = "other-cluster" }},
		{name: "different-uid", change: func(p *operationReleasePolicy) { p.Cases[1].CronJobSuspension.UID = "different-uid" }},
		{name: "different-namespace", change: func(p *operationReleasePolicy) { p.Cases[1].CronJobSuspension.Namespace = "other" }},
		{name: "different-name", change: func(p *operationReleasePolicy) { p.Cases[1].CronJobSuspension.Name = "other" }},
		{name: "resume-is-pause", change: func(p *operationReleasePolicy) { p.Cases[1].CronJobSuspension.Suspended = new(true) }},
		{name: "failed-resume", change: func(p *operationReleasePolicy) { p.Cases[1].ExpectedStatus = "failed" }},
		{name: "missing-resume", change: func(p *operationReleasePolicy) { p.CronJobSuspensionPairs[0].ResumeCase = "missing" }},
		{name: "duplicate-use", change: func(p *operationReleasePolicy) {
			p.Cases = append(p.Cases, operationReleaseCase{Name: "third"}, operationReleaseCase{Name: "fourth"})
			p.CronJobSuspensionPairs = append(p.CronJobSuspensionPairs, releaseCronJobSuspensionPair{
				Name: "reused", PauseCase: p.Cases[0].Name, ResumeCase: p.Cases[1].Name,
			})
		}},
		{name: "orphan-successful-action", change: func(p *operationReleasePolicy) {
			unpaired := p.Cases[0]
			unpaired.Name = "unpaired"
			p.Cases = append(p.Cases, unpaired)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _, _ := cronJobSuspensionPairFixture(t)
			if tc.change != nil {
				tc.change(&f.policy)
			}
			if actual := validReleaseCronJobSuspensionPairs(f.policy); actual != tc.valid {
				t.Fatalf("policy validity = %v, want %v", actual, tc.valid)
			}
		})
	}
}

func cronJobSuspensionPairFixture(t *testing.T) (releaseGateFixture, operations.CronJobSuspensionEvidenceReport, operations.CronJobSuspensionEvidenceReport) {
	t.Helper()
	f, pause := cronJobSuspensionReleaseFixture(t, true)
	nextCase := f.policy.Cases[0]
	nextCase.Name = "resume"
	target := *nextCase.CronJobSuspension
	target.Suspended = new(false)
	nextCase.CronJobSuspension = &target
	f.policy.Cases = append(f.policy.Cases, nextCase)
	f.policy.CronJobSuspensionPairs = []releaseCronJobSuspensionPair{
		{Name: "nightly-round-trip", PauseCase: f.policy.Cases[0].Name, ResumeCase: nextCase.Name},
	}
	nextRecord := f.records[0]
	nextRecord.Name, nextRecord.Operation = nextCase.Name, "op-resume"
	for _, file := range []*releaseArtifact{&nextRecord.LoadProfile, &nextRecord.RawResult, &nextRecord.Rollback} {
		file.Path = "resume-" + file.Path
		content := []byte(file.Path)
		writeReleaseFixture(t, f.root, file.Path, content)
		file.SHA256 = releaseSHA256(content)
	}
	f.records = append(f.records, nextRecord)
	resume := pause
	resume.Operation = nextRecord.Operation
	resume.Intent.Snapshot, resume.Intent.Suspended, resume.Intent.Generation = "snapshot-resume", false, pause.Observation.Generation
	resume.Lifecycle.Approval.Sequence, resume.Lifecycle.Dispatch.Sequence, resume.Lifecycle.Complete.Sequence = 21, 22, 23
	resume.Lifecycle.Approval.RecordedAt = pause.CheckedAt.Add(15 * time.Second)
	resume.Lifecycle.Dispatch.RecordedAt = pause.CheckedAt.Add(30 * time.Second)
	resume.Lifecycle.Complete.RecordedAt = pause.CheckedAt.Add(time.Minute)
	resume.StartedAt, resume.CheckedAt = resume.Lifecycle.Complete.RecordedAt.Add(time.Second), resume.Lifecycle.Complete.RecordedAt.Add(2*time.Second)
	resume.Observation = &provider.CronJobSuspensionObservation{
		UID: resume.Intent.UID, Generation: resume.Intent.Generation + 1, Suspended: new(false), Marker: resume.Operation,
	}
	return f, pause, resume
}

func writeCronJobSuspensionPairEvidence(t *testing.T, f *releaseGateFixture, index int, evidence *operations.CronJobSuspensionEvidenceReport) {
	t.Helper()
	for _, e := range []*operations.OperationEvent{&evidence.Lifecycle.Approval, &evidence.Lifecycle.Dispatch, &evidence.Lifecycle.Complete} {
		e.CursorFingerprint = e.CursorFingerprintFor(evidence.Operation)
	}
	data := marshalReleasePreflightFixture(t, evidence)
	path := evidence.Operation + "-cronjob-suspension.json"
	writeReleaseFixture(t, f.root, path, data)
	f.records[index].CronJobSuspension = &releaseArtifact{Path: path, SHA256: releaseSHA256(data)}
}

func serveCronJobSuspensionPairFixture(t *testing.T, f releaseGateFixture,
	pause, resume operations.CronJobSuspensionEvidenceReport,
) *httptest.Server {
	t.Helper()
	byID := map[string]operations.CronJobSuspensionEvidenceReport{pause.Operation: pause, resume.Operation: resume}
	return serveReleaseFixture(t, f, func(r *http.Request, data any) (int, any) {
		if op, ok := data.(operations.Operation); ok {
			proof := byID[op.ID]
			op.ResourceKind, op.CronJobSuspensionIntent = provider.KubernetesCluster, &proof.Intent
			op.OutcomeReason = operations.CronJobSuspensionObserved
			op.CreatedAt = proof.Lifecycle.Approval.RecordedAt.Add(-time.Second)
			completed := proof.Lifecycle.Complete.RecordedAt
			op.UpdatedAt = &completed
			return http.StatusOK, op
		}
		for id, proof := range byID {
			if strings.HasSuffix(r.URL.Path, "/"+id+"/events") {
				lifecycle := proof.Lifecycle
				created := operations.OperationEvent{Sequence: lifecycle.Approval.Sequence - 1,
					Status: "awaiting_approval", RecordedAt: lifecycle.Approval.RecordedAt.Add(-time.Second)}
				created.CursorFingerprint = created.CursorFingerprintFor(id)
				return http.StatusOK, operations.EventPage{
					Events:    []operations.OperationEvent{created, lifecycle.Approval, lifecycle.Dispatch, lifecycle.Complete},
					NextAfter: lifecycle.Complete.Sequence,
				}
			}
		}
		return http.StatusOK, data
	})
}
