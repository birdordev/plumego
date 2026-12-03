package commands

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/models"
)

func TestVerifyReclaimRelease(t *testing.T) {
	const token = "fixture-bare-metal-auditor"
	for _, tc := range []struct {
		name, issue, tamper string
		change              func(*reclaimReleaseFixture)
		localOnly           bool
		corruptSignature    bool
		forbidden           bool
	}{
		{name: "normal"},
		{name: "stale account credential", issue: "live reclaim receipt", change: func(f *reclaimReleaseFixture) {
			f.receipt.CredentialStale = true
		}},
		{name: "interrupted offline evidence", issue: "live reclaim receipt", change: func(f *reclaimReleaseFixture) {
			f.receipt.EvidenceStale = true
		}},
		{name: "consumed", change: func(f *reclaimReleaseFixture) {
			f.receipt.State, f.receipt.ConsumedAt = "consumed", new(f.policy.From.Add(4*time.Minute))
		}},
		{name: "approved transfer", change: func(f *reclaimReleaseFixture) { f.transferReceipt() }},
		{name: "transfer after recovery", change: func(f *reclaimReleaseFixture) {
			f.recoverReceipt()
			f.transferReceipt()
		}},
		{name: "target is source", issue: "policy or scope", localOnly: true, change: func(f *reclaimReleaseFixture) {
			f.policy.TargetProject = f.policy.Project
		}},
		{name: "verified but not transferred", issue: "live reclaim receipt", change: func(f *reclaimReleaseFixture) {
			f.policy.TargetProject = "successor"
		}},
		{name: "legacy consumption with required transfer", issue: "live reclaim receipt", change: func(f *reclaimReleaseFixture) {
			f.transferReceipt()
			f.receipt.Transfer = nil
		}},
		{name: "wrong destination", issue: "live reclaim receipt", change: func(f *reclaimReleaseFixture) {
			f.transferReceipt()
			f.receipt.Transfer.TargetProject = "other"
		}},
		{name: "wrong transfer revision", issue: "live reclaim receipt", change: func(f *reclaimReleaseFixture) {
			f.transferReceipt()
			f.receipt.Transfer.OwnershipRevision++
		}},
		{name: "transfer before validation", issue: "live reclaim receipt", change: func(f *reclaimReleaseFixture) {
			f.transferReceipt()
			f.receipt.Transfer.OccurredAt = f.receipt.ClaimedAt.Add(time.Second)
		}},
		{name: "transfer after consumption", issue: "live reclaim receipt", change: func(f *reclaimReleaseFixture) {
			f.transferReceipt()
			f.receipt.Transfer.OccurredAt = f.receipt.ConsumedAt.Add(time.Second)
		}},
		{name: "recovered", change: func(f *reclaimReleaseFixture) { f.recoverReceipt() }},
		{name: "wrong recovery digest", issue: "live reclaim receipt", change: func(f *reclaimReleaseFixture) {
			f.recoverReceipt()
			f.receipt.Recovery.IsolationSHA256 = strings.Repeat("9", 64)
		}},
		{name: "recovery materials too late", issue: "valid isolation observation", change: func(f *reclaimReleaseFixture) {
			f.recoverReceipt()
			f.receipt.Recovery.RequestedAt = f.policy.From.Add(105 * time.Second)
		}},
		{name: "wrong receipt device", issue: "live reclaim receipt", change: func(f *reclaimReleaseFixture) {
			f.receipt.SystemID = "8263d587-bc85-4694-a151-04809e7af9b7"
		}},
		{name: "scope mismatch", issue: "live reclaim receipt", change: func(f *reclaimReleaseFixture) {
			f.receipt.Account = "different-bmc"
		}},
		{name: "wrong ownership revision", issue: "live reclaim receipt", change: func(f *reclaimReleaseFixture) {
			f.receipt.OwnershipRevision++
		}},
		{name: "same approver", issue: "live reclaim receipt", change: func(f *reclaimReleaseFixture) {
			f.receipt.Reviewer = f.receipt.Requester
		}},
		{name: "outside approved window", issue: "live reclaim receipt", change: func(f *reclaimReleaseFixture) {
			f.policy.Until = f.policy.From.Add(2 * time.Minute)
		}},
		{name: "other build", issue: "API build revision", change: func(f *reclaimReleaseFixture) {
			f.build = strings.Repeat("b", 40)
		}},
		{name: "missing approved disk", issue: "disk inventory", change: func(f *reclaimReleaseFixture) {
			f.sanitization.Disks = f.sanitization.Disks[:1]
		}},
		{name: "wrong disk method", issue: "sanitization result", change: func(f *reclaimReleaseFixture) {
			f.sanitization.Disks[0].Method = "different-method"
		}},
		{name: "implicit disk result", issue: "sanitization result", change: func(f *reclaimReleaseFixture) {
			f.sanitization.Disks[0].Verified = nil
		}},
		{name: "same result files", issue: "sanitization result", change: func(f *reclaimReleaseFixture) {
			f.sanitization.Disks[1].Raw = f.sanitization.Disks[0].Raw
		}},
		{name: "missing approved network", issue: "device and networks", change: func(f *reclaimReleaseFixture) {
			f.isolation.Networks = f.isolation.Networks[:1]
		}},
		{name: "network reachable", issue: "valid isolation observation", change: func(f *reclaimReleaseFixture) {
			f.isolation.Networks[0].Blocked = new(false)
		}},
		{name: "isolation ended before completion", issue: "sanitization result", change: func(f *reclaimReleaseFixture) {
			f.isolation.Networks[0].Through = f.policy.From.Add(85 * time.Second)
		}},
		{name: "wrong material device", issue: "disk inventory", change: func(f *reclaimReleaseFixture) {
			f.sanitization.SystemID = "8263d587-bc85-4694-a151-04809e7af9b7"
		}},
		{name: "network probe shows access", issue: "valid isolation observation", change: func(f *reclaimReleaseFixture) {
			f.isolation.Networks[1].Blocked = new(false)
		}},
		{name: "duplicate approval entry", issue: "policy or scope", localOnly: true, change: func(f *reclaimReleaseFixture) {
			f.policy.Disks[1] = f.policy.Disks[0]
		}},
		{name: "wrong API origin", issue: "policy or scope", localOnly: true, change: func(f *reclaimReleaseFixture) {
			f.policy.APIBase = "https://another.example.invalid"
		}},
		{name: "unauthorized API", issue: "HTTP 403", forbidden: true},
		{name: "tampered rollback", issue: "signed references", tamper: "rollback.log"},
		{name: "tampered disk output", issue: "sanitization result", tamper: "disk-a.log"},
		{name: "tampered isolation output", issue: "valid isolation observation", tamper: "tenant-a.log"},
		{name: "tampered signature", issue: "signature is invalid", localOnly: true, corruptSignature: true},
		{name: "policy bytes changed", issue: "does not match the approved policy", tamper: "policy.json", localOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newReclaimReleaseFixture()
			var calls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+token ||
					r.URL.Path != "/v1/tenants/lab/projects/compute/bare-metal/reclaims/reclaim-7" {
					t.Error("unexpected reclaim verification request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if tc.forbidden {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				w.Header().Set(models.BuildRevisionHeader, fixture.build)
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(map[string]any{"data": fixture.receipt}); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(server.Close)
			fixture.policy.APIBase = server.URL
			dir := t.TempDir()
			fixture.writeMaterials(t, dir)
			if tc.change != nil {
				tc.change(&fixture)
			}
			payload, signature, approvedFiles := fixture.signArchive(t, dir)
			if tc.corruptSignature {
				signature[0] ^= 1
			}
			writeReclaimFixtureFile(t, dir, "evidence.sig", signature)
			if tc.tamper != "" {
				path := filepath.Join(dir, tc.tamper)
				data := []byte("wrong artifact")
				if tc.tamper == "policy.json" {
					raw, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					data = append(raw, '\n')
				}
				if err := os.WriteFile(path, data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var output bytes.Buffer
			err := RunOperationsClient(t.Context(), []string{"verify-reclaim-release", "lab", "compute",
				"--policy", filepath.Join(dir, "policy.json"), "--artifacts", dir, "--signature", filepath.Join(dir, "evidence.sig")},
				server.URL, token, bytes.NewReader(payload), &output, server.Client().Transport)
			wantCalls := int32(1)
			if tc.localOnly {
				wantCalls = 0
			}
			if calls.Load() != wantCalls {
				t.Fatalf("performed %d read requests, want %d", calls.Load(), wantCalls)
			}
			if tc.issue != "" {
				if err == nil || !strings.Contains(err.Error(), tc.issue) || output.Len() != 0 {
					t.Fatalf("got error=%v report=%q, want %q", err, output.String(), tc.issue)
				}
				return
			}
			var report reclaimReleaseReport
			if err != nil || json.Unmarshal(output.Bytes(), &report) != nil || report.Receipt.ID != fixture.receipt.ID ||
				report.PolicySHA256 != approvedFiles.PolicySHA256 || report.EvidenceSHA256 != releaseSHA256(payload) ||
				report.Measurements.VerifiedDisks != 2 || report.Measurements.IsolatedNetworks != 2 ||
				!report.Measurements.Isolation.From.Equal(fixture.isolation.Networks[1].From) ||
				!report.Measurements.Isolation.Through.Equal(fixture.isolation.Networks[0].Through) ||
				strings.Contains(output.String(), "private ") {
				t.Fatalf("invalid reclaim release report=%+v, error=%v", report, err)
			}
			if target := fixture.policy.TargetProject; target != "" && (report.Receipt.Transfer == nil ||
				report.Receipt.Transfer.TargetProject != target || report.Receipt.Transfer.OwnershipRevision != fixture.receipt.OwnershipRevision+1) {
				t.Fatalf("invalid reclaim transfer: %+v", report.Receipt.Transfer)
			}
		})
	}
}
