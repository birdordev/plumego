package kvmtest

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/kvm"
)

type evacuationTrial struct {
	checkpointAt, failureAt, restoredAt time.Time
	isolation, request, cleanup         map[string]string
}

func verifyEvacuationReleaseFixture(t *testing.T, a *hostFenceArchive, api http.Handler, vm kvm.VM, migration string,
	image kvm.BootImageSpec, trial evacuationTrial) {
	t.Helper()
	build := strings.Repeat("d", 40)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, build)
		api.ServeHTTP(w, r)
	}))
	defer server.Close()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	guest := []byte("test fixture guest checkpoint read after target restore")
	policy := map[string]any{
		"version": 1, "tenant": "lab", "project": "compute", "site": "site-a",
		"api_base": server.URL, "api_revision": build, "reviewer_public_key": hex.EncodeToString(public),
		"vm_id": vm.ID, "migration_id": migration, "source_host": "host-one", "source_uuid": fixtureKVMUUID,
		"target_host": fixtureMigrationHost, "target_uuid": fixtureMigrationUUID,
		"bmc_system_uuid": fixtureFenceBMC, "source_fence_generation": 2, "isolated_networks": []string{"app"},
		"ipv4": vm.Address, "image_id": image.ID, "image_sha256": image.SHA256, "guest_checkpoint_sha256": hostFenceDigest(guest),
		"from": a.from, "until": a.now(), "max_rpo_ms": 60_000, "max_rto_ms": 60_000,
	}
	checkpoint := a.record("guest-checkpoint.log", []byte("fixture guest checkpoint timestamp and checksum"))
	failure := a.record("guest-failure.log", []byte("fixture independent failure probe"))
	rollback := a.record("rollback.log", []byte("fixture rollback rehearsed while preserving the old boot volume"))
	files := map[string]any{
		"version": 1, "fence_revision": a.isolationRevision, "running_revision": vm.Revision,
		"checkpoint_at": trial.checkpointAt, "failure_at": trial.failureAt, "restored_at": trial.restoredAt,
		"checkpoint_record": checkpoint, "failure_record": failure, "rollback": rollback,
		"isolation": trial.isolation, "request_evidence": trial.request, "source_cleanup": trial.cleanup,
		"restored_data": a.record("guest-data.bin", guest),
	}
	var output bytes.Buffer
	run := func(token string, signed bool, policy, files map[string]any) error {
		rawPolicy := a.encode(policy)
		files["policy_sha256"] = hostFenceDigest(rawPolicy)
		rawFiles := a.encode(files)
		signature := ed25519.Sign(private, rawFiles)
		if !signed {
			signature[0] ^= 1
		}
		args := []string{"verify-evacuation-release", "lab", "compute", "--policy", a.write("evacuation-policy.json", rawPolicy),
			"--artifacts", a.dir, "--signature", a.write("evacuation.sig", signature)}
		output.Reset()
		return commands.RunOperationsClient(t.Context(), args, server.URL, token, bytes.NewReader(rawFiles),
			&output, server.Client().Transport)
	}
	if err := run(fixtureKVMOperator, true, policy, maps.Clone(files)); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Records struct {
			Migration kvm.ColdMigration  `json:"migration"`
			Running   kvm.VMHistoryEvent `json:"running"`
			Target    kvm.Placement      `json:"target_placement"`
		} `json:"records"`
		Measurements struct {
			RPO int64 `json:"observed_rpo_ms"`
			RTO int64 `json:"observed_rto_ms"`
		} `json:"measurements"`
	}
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Records.Migration.ID != migration || report.Records.Running.Revision != vm.Revision ||
		report.Records.Target.IPv4Assignment != vm.IPv4Assignment || report.Measurements.RPO < 0 || report.Measurements.RTO < 1 {
		t.Fatalf("unexpected KVM evacuation release report: %+v", report)
	}
	for _, c := range []struct {
		name, token, issue string
		signed             bool
		alter              func(map[string]any, map[string]any)
	}{
		{name: "signature", token: fixtureKVMOperator, issue: "signature is invalid"},
		{name: "cross tenant", token: fixtureKVMGuest, signed: true, issue: "HTTP 403"},
		{name: "restore precedes target boot", token: fixtureKVMOperator, signed: true, issue: "history does not verify",
			alter: func(_ map[string]any, files map[string]any) {
				files["restored_at"] = report.Records.Running.OccurredAt.Add(-time.Microsecond)
			}},
		{name: "recovery point exceeds limit", token: fixtureKVMOperator, signed: true, issue: "exceeds the approved recovery window",
			alter: func(policy, files map[string]any) {
				policy["from"] = trial.failureAt.Add(-2 * time.Second)
				policy["max_rpo_ms"] = 0
				files["checkpoint_at"] = trial.failureAt.Add(-time.Second)
			}},
		{name: "alternate cleanup evidence", token: fixtureKVMOperator, signed: true, issue: "independent cleanup",
			alter: func(_ map[string]any, files map[string]any) {
				raw := map[string]any{}
				file, err := os.ReadFile(filepath.Join(a.dir, trial.cleanup["path"]))
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(file, &raw); err != nil {
					t.Fatal(err)
				}
				raw["inspected_at"] = report.Records.Running.OccurredAt
				files["source_cleanup"] = a.record("different-cleanup.json", a.encode(raw))
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			casePolicy, caseFiles := maps.Clone(policy), maps.Clone(files)
			if c.alter != nil {
				c.alter(casePolicy, caseFiles)
			}
			err := run(c.token, c.signed, casePolicy, caseFiles)
			if err == nil || !strings.Contains(err.Error(), c.issue) || output.Len() != 0 {
				t.Fatalf("expected %q, received %v and %q", c.issue, err, output.String())
			}
		})
	}
}
