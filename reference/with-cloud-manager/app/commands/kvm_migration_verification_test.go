package commands

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/kvm"
)

type migrationVerificationFixture struct {
	policy      migrationVerificationPolicy
	evidence    signedMigrationMeasurements
	trace       migrationTrace
	receipt     kvm.LiveMigration
	target      kvm.Host
	apiRevision string
	guestAfter  []byte
}

func TestVerifyLiveMigration(t *testing.T) {
	for _, test := range []struct {
		name, wantError  string
		change           func(*migrationVerificationFixture)
		forbidden        bool
		corruptSignature bool
	}{
		{name: "verified"},
		{name: "different target", wantError: "target host does not match", change: func(f *migrationVerificationFixture) {
			f.target.UUID = f.policy.SourceUUID
		}},
		{name: "different revision", wantError: "approved completed handoff", change: func(f *migrationVerificationFixture) {
			f.evidence.Revision++
		}},
		{name: "legacy handoff", wantError: "approved completed handoff", change: func(f *migrationVerificationFixture) {
			f.receipt.VerifiedSourceUUID = ""
		}},
		{name: "bad timeline", wantError: "approved completed handoff", change: func(f *migrationVerificationFixture) {
			f.receipt.DepartedAt = f.receipt.PreparedAt
		}},
		{name: "continuity not covered", wantError: "do not bracket", change: func(f *migrationVerificationFixture) {
			f.trace.Samples = f.trace.Samples[:4]
		}},
		{name: "missing probe value", wantError: "explicit and strictly ordered", change: func(f *migrationVerificationFixture) {
			f.trace.Samples[2].Successful = nil
		}},
		{name: "duplicate timestamp", wantError: "explicit and strictly ordered", change: func(f *migrationVerificationFixture) {
			f.trace.Samples[2].At = f.trace.Samples[1].At
		}},
		{name: "sampling gap", wantError: "sampling gap", change: func(f *migrationVerificationFixture) {
			f.trace.Samples = append(f.trace.Samples[:1], f.trace.Samples[2:]...)
		}},
		{name: "success gap", wantError: "success gap exceeds", change: func(f *migrationVerificationFixture) {
			f.policy.MaxSuccessGapMS = 1999
		}},
		{name: "guest digest mismatch", wantError: "artifact does not match", change: func(f *migrationVerificationFixture) {
			f.guestAfter = []byte("altered")
		}},
		{name: "guest samples too early", wantError: "guest data observations", change: func(f *migrationVerificationFixture) {
			f.evidence.AfterAt = *f.receipt.DispatchedAt
		}},
		{name: "mixed build", wantError: "API build revision", change: func(f *migrationVerificationFixture) {
			f.apiRevision = strings.Repeat("b", 40)
		}},
		{name: "wrong project", forbidden: true, wantError: "HTTP 403"},
		{name: "wrong signature", corruptSignature: true, wantError: "signature is invalid"},
	} {
		t.Run(test.name, func(t *testing.T) {
			const token = "fixture-migration-auditor"
			const marker = "approved guest integrity marker"
			f := newMigrationVerificationFixture(marker)
			if test.change != nil {
				test.change(&f)
			}
			site := "/v1/tenants/lab/projects/compute/kvm/sites/site-a"
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != "GET" || req.Header.Get("Authorization") != "Bearer "+token {
					t.Error("unexpected request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if test.forbidden {
					http.Error(w, "private error", http.StatusForbidden)
					return
				}
				var record any
				revision := f.policy.APIRevision
				switch req.URL.Path {
				case site + "/vms/" + f.policy.VM + "/live-migrations/" + f.policy.Migration:
					record = f.receipt
				case site + "/hosts/" + f.policy.TargetHost:
					record, revision = f.target, f.apiRevision
				default:
					t.Error("unexpected verification target")
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.Header().Set(models.BuildRevisionHeader, revision)
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(map[string]any{"data": record}); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			public, private, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatal(err)
			}
			f.policy.APIBase, f.policy.ReviewerPublicKey = server.URL, hex.EncodeToString(public)
			policy := encodeMigrationFixture(t, f.policy)
			trace := encodeMigrationFixture(t, f.trace)
			rollback := []byte("rollback and observations reviewed in the site")
			dir := t.TempDir()
			writeReleaseFixture(t, dir, "trace.json", trace)
			writeReleaseFixture(t, dir, "before.dat", []byte(marker))
			writeReleaseFixture(t, dir, "after.dat", f.guestAfter)
			writeReleaseFixture(t, dir, "rollback.log", rollback)
			f.evidence.PolicySHA256 = releaseSHA256(policy)
			f.evidence.Trace = releaseArtifact{Path: "trace.json", SHA256: releaseSHA256(trace)}
			f.evidence.Before = releaseArtifact{Path: "before.dat", SHA256: f.policy.IntegritySHA256}
			f.evidence.After = releaseArtifact{Path: "after.dat", SHA256: f.policy.IntegritySHA256}
			f.evidence.Rollback = releaseArtifact{Path: "rollback.log", SHA256: releaseSHA256(rollback)}
			payload := append(encodeMigrationFixture(t, f.evidence), '\n')
			signature := ed25519.Sign(private, payload)
			if test.corruptSignature {
				signature[0] ^= 1
			}
			args := []string{"verify-live-migration", "lab", "compute", "--policy", writeReleaseFixture(t, dir, "policy.json", policy),
				"--artifacts", dir, "--signature", writeReleaseFixture(t, dir, "evidence.sig", signature)}
			var output bytes.Buffer
			err = RunOperationsClient(t.Context(), args, server.URL, token, bytes.NewReader(payload), &output, server.Client().Transport)
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) || strings.Contains(err.Error(), "private error") || output.Len() != 0 {
					t.Fatalf("unexpected verification result: %s %v", output.String(), err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var report migrationVerificationReport
			if err := json.Unmarshal(output.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if report.Measurements.Samples != 6 || report.Measurements.Failed != 1 ||
				report.Measurements.LargestSampleGapMS != 1000 || report.Measurements.LargestSuccessGapMS != 2000 ||
				report.Receipt.ID != f.receipt.ID || report.Receipt.Revision != f.evidence.Revision ||
				report.TargetUUID != f.target.UUID || report.APIRevision != f.policy.APIRevision ||
				report.PolicySHA256 != releaseSHA256(policy) || report.EvidenceSHA256 != releaseSHA256(payload) ||
				report.Before != f.evidence.Before || report.After != f.evidence.After ||
				!report.BeforeAt.Equal(f.evidence.BeforeAt) || !report.AfterAt.Equal(f.evidence.AfterAt) ||
				strings.Contains(output.String(), marker) {
				t.Fatalf("unexpected verification report: %s", output.Bytes())
			}
		})
	}
}

func newMigrationVerificationFixture(marker string) migrationVerificationFixture {
	from := time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)
	at := func(seconds int) *time.Time { value := from.Add(time.Duration(seconds) * time.Second); return &value }
	p := migrationVerificationPolicy{
		Version: 1, Tenant: "lab", Project: "compute", Site: "site-a", Migration: "site-probe",
		VM: "a0d29d46-3637-456f-8b4b-38381afc79a1", SourceHost: "host-one", TargetHost: "host-two",
		SourceUUID: "feaa8a19-4765-4bb4-a383-3a1011ba0001", TargetUUID: "feaa8a19-4765-4bb4-a383-3a1011ba0002",
		From: from, Until: *at(10), APIRevision: strings.Repeat("a", 40), IntegritySHA256: releaseSHA256([]byte(marker)),
		MaxSampleGapMS: 1000, MaxSuccessGapMS: 2000,
	}
	receipt := kvm.LiveMigration{LiveMigrationInput: kvm.LiveMigrationInput{ID: p.Migration, Target: p.TargetHost},
		VM: p.VM, Source: p.SourceHost, Placement: "placement-1", Requester: "admin", Reviewer: "approver",
		Revision: 6, Status: "completed", SourceGeneration: 1, TargetGeneration: 1, NetworkSHA256: strings.Repeat("c", 64),
		RequestedAt: *at(1), ReviewedAt: at(2), PreparedAt: at(3), DispatchedAt: at(5), DepartedAt: at(7), CompletedAt: at(8),
		PreparedSourceUUID: p.SourceUUID, VerifiedSourceUUID: p.SourceUUID}
	trace := migrationTrace{Version: 1, VM: p.VM, Migration: p.Migration}
	for i := 4; i <= 9; i++ {
		success := i != 6
		trace.Samples = append(trace.Samples, migrationSample{At: *at(i), Successful: &success})
	}
	return migrationVerificationFixture{policy: p, receipt: receipt, trace: trace,
		evidence:   signedMigrationMeasurements{Version: 1, Revision: receipt.Revision, BeforeAt: *at(4), AfterAt: *at(9)},
		target:     kvm.Host{HostSpec: kvm.HostSpec{ID: p.TargetHost, UUID: p.TargetUUID}, Site: p.Site, Generation: 1},
		guestAfter: []byte(marker), apiRevision: p.APIRevision}
}

func encodeMigrationFixture(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
