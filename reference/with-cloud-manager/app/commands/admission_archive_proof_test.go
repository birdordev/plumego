package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/operations"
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
	seed := func(source delivery.ArchiveBinding, number int, id, resourceKind string, at time.Time) {
		t.Helper()
		event := delivery.AdmissionEvent{DeliveryID: fmt.Sprintf("00000000-0000-4000-8000-%012x", number),
			Sequence: fmt.Sprint(number), SchemaVersion: 1, Type: delivery.AdmissionTopic, OccurredAt: at, AcceptedAt: at,
			Tenant: source.Tenant, Project: source.Project, OperationID: id, AdmissionID: "cmp-op-admission-v1:" + id,
			Account: "account", Region: "region", ResourceKind: resourceKind, Action: "start", Status: "queued"}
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
	draft := func(review admissionReview) ([]byte, error) {
		t.Helper()
		data, err := json.Marshal(review)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err = RunAdmissionArchiveProof(ctx, archive, binding.Source, bytes.NewReader(data), &out)
		return out.Bytes(), err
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
}
