package commands

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestArchiveReviewRejectsInvalidJSON(t *testing.T) {
	for _, bad := range []string{`{"outcomes":[],"OUTCOMES":[]}`, `{"outcomes":null}`, `{"outcomes":[],"extra":true}`, `{"outcomes":[]}{}`} {
		if _, err := readAdmissionReview(strings.NewReader(bad)); !errors.Is(err, errInvalidAdmissionReview) {
			t.Fatalf("invalid review accepted: %s (%v)", bad, err)
		}
	}
}

func TestAcceptanceAdmissionArchiveProof(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	archive := delivery.NewAdmissionArchive(db)
	if err := archive.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	binding := delivery.ArchiveBinding{Source: "primary", Sink: "archive", Tenant: "tenant", Project: "project",
		Secret: "fixture-admission-proof-signing-material"}
	start := time.Date(2026, 11, 29, 1, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	seed := func(source delivery.ArchiveBinding, number int, id, resourceKind string, at time.Time, targets ...[2]string) {
		t.Helper()
		event := delivery.AdmissionEvent{DeliveryID: fmt.Sprintf("00000000-0000-4000-8000-%012x", number),
			Sequence: fmt.Sprint(number), SchemaVersion: 1, Type: delivery.AdmissionTopic, OccurredAt: at, AcceptedAt: at,
			Tenant: source.Tenant, Project: source.Project, OperationID: id, AdmissionID: "cmp-op-admission-v1:" + id,
			Account: "account", Region: "region", ResourceKind: resourceKind, Action: "start", Status: "queued"}
		if len(targets) != 0 {
			event.SchemaVersion, event.Action, event.AssetID, event.VolumeID = 2, "attach-volume", &targets[0][0], &targets[0][1]
		}
		raw, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		if err := archive.Record(ctx, source, event, raw); err != nil {
			t.Fatal(err)
		}
	}
	seed(binding, 1, "older-selected", "instance", start.Add(-time.Second))
	seed(binding, 2, "older-ignored", "instance", start.Add(-time.Second))
	seed(binding, 3, "first", "instance", start)
	seed(binding, 4, "last", "volume", end)
	seed(binding, 5, "future", "instance", end.Add(time.Microsecond))
	foreign := binding
	foreign.Source, foreign.Project = "foreign", "elsewhere"
	seed(foreign, 4, "last", "instance", end)
	seed(foreign, 6, "foreign-only", "instance", start)

	outcome := func(id string) reviewedOutcome {
		return reviewedOutcome{OperationID: id, Tenant: binding.Tenant, Project: binding.Project, Status: "failed"}
	}
	requestID := "provider-request-42"
	last := outcome("last")
	last.Status, last.ProviderRequestID = "succeeded", &requestID
	review := admissionReview{Version: 1, Generation: 4, FreezeEvidence: "test/freeze", Evidence: "test/readback",
		CoverageFrom: start, CutoffAt: end, Outcomes: []reviewedOutcome{last, outcome("older-selected"), outcome("first")}}
	draftFor := func(source string, review admissionReview) ([]byte, error) {
		t.Helper()
		data, err := json.Marshal(review)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err = RunAdmissionArchiveProof(ctx, archive, source, bytes.NewReader(data), &out)
		return out.Bytes(), err
	}
	draft := func(review admissionReview) ([]byte, error) {
		return draftFor(binding.Source, review)
	}
	body, err := draft(review)
	if err != nil {
		t.Fatal(err)
	}
	var proof operations.RecoveryProof
	if err := json.Unmarshal(body, &proof); err != nil {
		t.Fatal(err)
	}
	ops := proof.ExpectedOperations
	if proof.Validate() != nil || proof.Version != 2 || proof.Generation != 4 || len(ops) != 3 ||
		ops[0].ID != "older-selected" || !ops[0].AcceptedAt.Before(start) ||
		ops[1].ID != "first" || !ops[1].AcceptedAt.Equal(start) ||
		ops[2].ID != "last" || !ops[2].AcceptedAt.Equal(end) || ops[2].Status != "succeeded" ||
		ops[0].ResourceKind != "instance" || ops[1].ResourceKind != "instance" || ops[2].ResourceKind != "volume" ||
		ops[2].Project != binding.Project || ops[2].ProviderRequestID == nil || *ops[2].ProviderRequestID != requestID {
		t.Fatalf("unexpected proof draft: %+v", proof)
	}
	invalidVersion := review
	invalidVersion.Version = 2
	if body, err := draft(invalidVersion); !errors.Is(err, errInvalidAdmissionReview) || len(body) != 0 {
		t.Fatalf("review input unexpectedly used the draft version: %v", err)
	}
	otherProject := outcome("first")
	otherProject.Project = "wrong"
	for _, tc := range []struct {
		name     string
		outcomes []reviewedOutcome
		want     error
	}{
		{"missing outcome", review.Outcomes[:2], errReviewMissingOutcome},
		{"outside cutoff", append(append([]reviewedOutcome{}, review.Outcomes...), outcome("future")), errReviewMissingAdmission},
		{"different source", append(append([]reviewedOutcome{}, review.Outcomes...), outcome("foreign-only")), errReviewMissingAdmission},
		{"tenant and project mismatch", []reviewedOutcome{last, outcome("older-selected"), otherProject}, errReviewScopeMismatch},
		{"duplicate outcome", []reviewedOutcome{last, last}, errDuplicateReview},
	} {
		t.Run(tc.name, func(t *testing.T) {
			modified := review
			modified.Outcomes = tc.outcomes
			body, err := draft(modified)
			if !errors.Is(err, tc.want) || len(body) != 0 {
				t.Fatalf("unexpected result for %s: %s, %v", tc.name, body, err)
			}
		})
	}
	review.Outcomes = []reviewedOutcome{review.Outcomes[2], review.Outcomes[1], review.Outcomes[0]}
	if reordered, err := draft(review); err != nil || !bytes.Equal(body, reordered) {
		t.Fatalf("review order changed the draft: %v", err)
	}
	mixed := binding
	mixed.Source = "mixed"
	seed(mixed, 7, "typed-target", "instance", start, [2]string{"ins-original", "disk-original"})
	seed(mixed, 8, "legacy-target", "instance", end)
	review.Outcomes = []reviewedOutcome{outcome("typed-target"), outcome("legacy-target")}
	checkTargets := func(want int) {
		t.Helper()
		body, err := draftFor(mixed.Source, review)
		var proof operations.RecoveryProof
		if decodeErr := json.Unmarshal(body, &proof); err != nil || decodeErr != nil || proof.Validate() != nil ||
			proof.Version != operations.RecoveryProofVersion || len(proof.ExpectedOperations) != want ||
			proof.RequireArchiveResourceBinding != review.RequireArchiveResourceBinding {
			t.Fatalf("resource proof did not match the review: %v %v", err, decodeErr)
		}
		typed := proof.ExpectedOperations[0]
		if typed.AssetID == nil || *typed.AssetID != "ins-original" || typed.VolumeID == nil || *typed.VolumeID != "disk-original" {
			t.Fatal("draft dropped the archived targets")
		}
		if want == 2 && (proof.ExpectedOperations[1].AssetID != nil || proof.ExpectedOperations[1].VolumeID != nil) {
			t.Fatal("draft invented targets for the legacy record")
		}
	}
	checkTargets(2)
	review.RequireArchiveResourceBinding = true
	if body, err := draftFor(mixed.Source, review); !errors.Is(err, errInvalidAdmissionReview) || len(body) != 0 {
		t.Fatalf("strict draft accepted the legacy record: %v", err)
	}
	review.Outcomes, review.CutoffAt = review.Outcomes[:1], start.Add(time.Second)
	checkTargets(1)

	clientReceipt := operationAdmissionReceipt{ID: "typed-target", CreatedAt: start,
		operationAdmissionScope: operationAdmissionScope{Account: "account", Region: "region", Action: "attach-volume",
			ResourceKind: provider.Instance, AssetID: "ins-original", VolumeID: "disk-original"}}
	client := operationAdmissionReport{Version: 1, APIBase: "https://cloud.example.test", Tenant: binding.Tenant, Project: binding.Project,
		From: start, Until: end, FinishedAt: end, ManifestSHA256: strings.Repeat("a", 64)}
	clientReport := func(t *testing.T, id string, digest string, project string) []byte {
		t.Helper()
		current := client
		current.Project = project
		current.Samples = []operationAdmissionSample{{Index: 1, Case: "attach", State: "accepted", HTTPStatus: http.StatusAccepted,
			SentAt: &start, RTTMS: 3, OperationIDs: []string{id}, ReceiptSHA256: []string{digest}}}
		raw, err := json.Marshal(current)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for _, tc := range []struct {
		name, operationID, project string
		changeTarget               bool
		addOutcome                 bool
		want                       error
	}{
		{name: "matching client receipt", operationID: clientReceipt.ID, project: binding.Project},
		{name: "missing from both archive and review", operationID: "missing-client-op", project: binding.Project, want: errReviewClientCoverage},
		{name: "reviewed but missing archive", operationID: "missing-client-op", project: binding.Project, addOutcome: true, want: errReviewClientMismatch},
		{name: "different archived target", operationID: clientReceipt.ID, project: binding.Project, changeTarget: true, want: errReviewClientMismatch},
		{name: "different project", operationID: clientReceipt.ID, project: "wrong", want: errReviewClientCoverage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evidence := clientReceipt
			evidence.ID = tc.operationID
			if tc.changeTarget {
				evidence.VolumeID = "disk-other"
			}
			raw := clientReport(t, evidence.ID, evidence.digest(), tc.project)
			selected := review
			selected.ClientReports = json.RawMessage("[" + string(raw) + "]")
			if tc.addOutcome {
				selected.Outcomes = append(append([]reviewedOutcome{}, selected.Outcomes...), outcome(evidence.ID))
			}
			draft, err := draftFor(mixed.Source, selected)
			if tc.want != nil {
				if !errors.Is(err, tc.want) || len(draft) != 0 || !strings.Contains(err.Error(), evidence.ID) {
					t.Fatalf("invalid client evidence yielded %s (%v)", draft, err)
				}
				return
			}
			var proof operations.RecoveryProof
			if decodeErr := json.Unmarshal(draft, &proof); err != nil || decodeErr != nil || proof.Validate() != nil ||
				len(proof.ClientReportSHA256) != 1 || proof.ClientReportSHA256[0] != releaseSHA256(raw) {
				t.Fatalf("draft did not bind the independent report: %s (%v, %v)", draft, err, decodeErr)
			}
			key, signer, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			pubPath, sigPath := filepath.Join(dir, "reviewer.pub"), filepath.Join(dir, "proof.sig")
			if err := os.WriteFile(pubPath, []byte(hex.EncodeToString(key)), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(sigPath, ed25519.Sign(signer, draft), 0600); err != nil {
				t.Fatal(err)
			}
			if signed, _, err := readOperationRecoveryProof(pubPath, sigPath, bytes.NewReader(draft)); err != nil || signed.Validate() != nil ||
				len(signed.ClientReportSHA256) != 1 || signed.ClientReportSHA256[0] != proof.ClientReportSHA256[0] {
				t.Fatalf("signed draft lost the client report digest: %v", err)
			}
			proof.ClientReportSHA256[0] = strings.Repeat("z", 64)
			if proof.Validate() == nil {
				t.Fatal("verifier accepted an invalid report digest")
			}
		})
	}
}
