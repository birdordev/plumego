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

func TestVerifyHostFenceRelease(t *testing.T) {
	const token = "fixture-kvm-release-reader"
	for _, tc := range []struct {
		name, issue, tamper string
		change              func(*hostFenceReleaseFixture)
		requests            int32
		badSignature        bool
	}{
		{name: "verified", requests: 3},
		{name: "tampered signature", issue: "signature is invalid", badSignature: true},
		{name: "wrong API origin", issue: "policy or scope", change: func(f *hostFenceReleaseFixture) {
			f.policy.APIBase = "https://different.example.invalid"
		}},
		{name: "mixed API builds", requests: 2, issue: "API build revision", change: func(f *hostFenceReleaseFixture) {
			f.pageBuild = strings.Repeat("b", 40)
		}},
		{name: "mixed revisions", requests: 2, issue: "snapshot changed", change: func(f *hostFenceReleaseFixture) {
			f.events[1].SnapshotRevision--
		}},
		{name: "ledger proof mismatch", requests: 2, issue: "live KVM fence history", change: func(f *hostFenceReleaseFixture) {
			f.events[1].Events[0].EvidenceSHA256 = strings.Repeat("8", 64)
		}},
		{name: "fence timeline outside window", requests: 2, issue: "live KVM fence history", change: func(f *hostFenceReleaseFixture) {
			f.events[1].Events[1].OccurredAt = f.policy.From.Add(-time.Second)
		}},
		{name: "wrong BMC target", requests: 3, issue: "power isolation", change: func(f *hostFenceReleaseFixture) {
			f.isolation.BMCSystemUUID = f.policy.HostUUID
		}},
		{name: "missing network", requests: 3, issue: "networks lack", change: func(f *hostFenceReleaseFixture) {
			f.isolation.Networks = nil
		}},
		{name: "network still accessible", requests: 3, issue: "networks lack", change: func(f *hostFenceReleaseFixture) {
			f.isolation.Networks[0].Blocked = new(false)
		}},
		{name: "old guests still present", requests: 3, issue: "rejoin inspection", change: func(f *hostFenceReleaseFixture) {
			f.rejoin.OldGuestsCleared = new(false)
		}},
		{name: "old report only stale generation", requests: 3, issue: "agent probes", change: func(f *hostFenceReleaseFixture) {
			f.agents.Old.Generation--
			f.agents.Old.Status = http.StatusPreconditionFailed
		}},
		{name: "wrong UUID equals approved", requests: 3, issue: "agent probes", change: func(f *hostFenceReleaseFixture) {
			f.agents.WrongHost.RequestUUID = f.policy.HostUUID
		}},
		{name: "replacement observed before approval", requests: 3, issue: "agent probes", change: func(f *hostFenceReleaseFixture) {
			f.agents.New.ReportedAt = f.policy.From.Add(60 * time.Second)
		}},
		{name: "host rotated again", requests: 3, issue: "live KVM host", change: func(f *hostFenceReleaseFixture) {
			f.host.Generation++
		}},
		{name: "replacement report missing", requests: 3, issue: "live KVM host", change: func(f *hostFenceReleaseFixture) {
			f.host.ReportedAt = nil
		}},
		{name: "host still drained", requests: 3, issue: "live KVM host", change: func(f *hostFenceReleaseFixture) {
			f.host.Draining = true
		}},
		{name: "same sequence with another receipt time", requests: 3, issue: "live KVM host", change: func(f *hostFenceReleaseFixture) {
			f.host.Sequence = f.agents.New.Sequence
		}},
		{name: "tampered network log", requests: 3, issue: "networks lack", tamper: "network.log"},
		{name: "tampered agent trace", requests: 3, issue: "signed references", tamper: "agents.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHostFenceReleaseFixture()
			var requests atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+token {
					t.Error("unexpected verification request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				build := f.policy.APIRevision
				var record any
				const host = "/v1/tenants/lab/projects/compute/kvm/sites/site-a/hosts/host-one"
				switch r.URL.Path {
				case host + "/fence":
					switch r.URL.Query().Get("after") {
					case "":
						record = f.events[0]
					case "previous":
						record, build = f.events[1], f.pageBuild
					default:
						t.Error("unexpected history continuation")
					}
				case host:
					record = f.host
				default:
					t.Error("unexpected KVM host scope")
				}
				if record == nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set(models.BuildRevisionHeader, build)
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(map[string]any{"data": record}); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(server.Close)
			f.policy.APIBase = server.URL
			dir := t.TempDir()
			f.writeProofs(t, dir)
			if tc.change != nil {
				tc.change(&f)
			}
			payload, signature, files := f.signArchive(t, dir)
			if tc.badSignature {
				signature[0] ^= 1
			}
			writeReclaimFixtureFile(t, dir, "evidence.sig", signature)
			if tc.tamper != "" {
				if err := os.WriteFile(filepath.Join(dir, tc.tamper), []byte("wrong bytes"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var output bytes.Buffer
			err := RunOperationsClient(t.Context(), []string{"verify-host-fence-release", "lab", "compute",
				"--policy", filepath.Join(dir, "policy.json"), "--signature", filepath.Join(dir, "evidence.sig"), "--artifacts", dir},
				server.URL, token, bytes.NewReader(payload), &output, server.Client().Transport)
			if requests.Load() != tc.requests {
				t.Fatalf("got %d requests, want %d", requests.Load(), tc.requests)
			}
			if tc.issue != "" {
				if err == nil || !strings.Contains(err.Error(), tc.issue) || output.Len() != 0 {
					t.Fatalf("error = %v, report = %s, expected %q", err, output.String(), tc.issue)
				}
				return
			}
			var report hostFenceReleaseReport
			if err != nil || json.Unmarshal(output.Bytes(), &report) != nil || report.PolicySHA256 != files.PolicySHA256 ||
				report.Host.Agent != f.policy.ReplacementAgent || report.Events.RejoinApproval.Generation != 3 ||
				report.Measurements.IsolatedNetworks != 1 || report.Measurements.ReplacementSequence != 1 ||
				!report.Measurements.WrongTargetRejectedAt.Equal(f.agents.WrongHost.ObservedAt) || strings.Contains(output.String(), "private ") {
				t.Fatalf("unexpected host fence release report: %+v, %v", report, err)
			}
		})
	}
}
