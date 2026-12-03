package commands

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
)

type reclaimReleaseFixture struct {
	receipt      operations.BareMetalReclaim
	policy       reclaimReleasePolicy
	sanitization reclaimSanitizationRecord
	isolation    reclaimIsolationRecord
	build        string
}

func newReclaimReleaseFixture() reclaimReleaseFixture {
	base := time.Now().UTC().Truncate(time.Second).Add(-15 * time.Minute)
	target := reclaimReleaseTarget{Account: "bmc-lab", Site: "site-a", SystemID: "ecfc2699-2cd1-433a-859c-f15353687d32", Reclaim: "reclaim-7"}
	disks := []reclaimReleaseDisk{{ID: "disk-a", Method: "approved-method-a"}, {ID: "disk-b", Method: "approved-method-b"}}
	revision := strings.Repeat("a", 40)
	return reclaimReleaseFixture{
		policy: reclaimReleasePolicy{Version: 1, Tenant: "lab", Project: "compute", OwnershipRevision: 6,
			reclaimReleaseTarget: target, APIRevision: revision, From: base, Until: base.Add(5 * time.Minute),
			Disks: disks, Networks: []string{"tenant-a", "tenant-b"}},
		build: revision,
		receipt: operations.BareMetalReclaim{ID: target.Reclaim, State: "verified", OwnershipRevision: 6,
			BareMetalReclaimInput: operations.BareMetalReclaimInput{Account: target.Account, Site: target.Site, SystemID: target.SystemID, Sanitizer: "site-runner"},
			Requester:             "operator", Reviewer: "approver", RequestedAt: base.Add(10 * time.Second),
			ReviewedAt: new(base.Add(20 * time.Second)), ClaimedAt: new(base.Add(30 * time.Second)), VerifiedAt: new(base.Add(3 * time.Minute))},
		sanitization: reclaimSanitizationRecord{Version: 1, reclaimReleaseTarget: target, Disks: []reclaimDiskOutcome{
			{reclaimReleaseDisk: disks[0], StartedAt: base.Add(time.Minute), CompletedAt: base.Add(80 * time.Second), Verified: new(true)},
			{reclaimReleaseDisk: disks[1], StartedAt: base.Add(70 * time.Second), CompletedAt: base.Add(90 * time.Second), Verified: new(true)},
		}},
		isolation: reclaimIsolationRecord{Version: 1, reclaimReleaseTarget: target, Networks: []reclaimNetworkProbe{
			{Network: "tenant-a", reclaimIsolationWindow: reclaimIsolationWindow{From: base.Add(35 * time.Second), Through: base.Add(100 * time.Second)}, Blocked: new(true)},
			{Network: "tenant-b", reclaimIsolationWindow: reclaimIsolationWindow{From: base.Add(42 * time.Second), Through: base.Add(115 * time.Second)}, Blocked: new(true)},
		}},
	}
}

func (f *reclaimReleaseFixture) recoverReceipt() {
	f.policy.Recovery = "lab-recovery"
	f.receipt.Recovery = &operations.BareMetalReclaimRecovery{
		ID: f.policy.Recovery, State: "verified", Requester: "recovery-manager", Reviewer: "recovery-approver",
		RequestedAt: f.policy.From.Add(2 * time.Minute), ReviewedAt: new(f.receipt.VerifiedAt.Add(time.Millisecond)),
	}
}

func (f *reclaimReleaseFixture) transferReceipt() {
	f.policy.TargetProject = "successor"
	f.receipt.State, f.receipt.ConsumedAt = "consumed", new(f.policy.From.Add(4*time.Minute))
	f.receipt.Transfer = &operations.BareMetalReclaimTransfer{
		TargetProject: f.policy.TargetProject, OwnershipRevision: f.policy.OwnershipRevision + 1,
		OccurredAt: f.receipt.ConsumedAt.Add(-time.Second),
	}
}

func writeReclaimFixtureFile(t *testing.T, dir, path string, data []byte) releaseArtifact {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, path), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return releaseArtifact{Path: path, SHA256: releaseSHA256(data)}
}

func marshalReclaimFixture(t *testing.T, record any) []byte {
	t.Helper()
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (f *reclaimReleaseFixture) writeMaterials(t *testing.T, dir string) {
	t.Helper()
	for i := range f.sanitization.Disks {
		disk := &f.sanitization.Disks[i]
		disk.Raw = writeReclaimFixtureFile(t, dir, disk.ID+".log", []byte("private device evidence "+disk.ID))
	}
	for i := range f.isolation.Networks {
		network := &f.isolation.Networks[i]
		network.Raw = writeReclaimFixtureFile(t, dir, network.Network+".log", []byte("private network evidence "+network.Network))
	}
}

func (f *reclaimReleaseFixture) signArchive(t *testing.T, dir string) ([]byte, []byte, signedReclaimFiles) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	f.policy.ReviewerPublicKey = hex.EncodeToString(public)
	policy := marshalReclaimFixture(t, f.policy)
	writeReclaimFixtureFile(t, dir, "policy.json", policy)
	files := signedReclaimFiles{Version: 1, PolicySHA256: releaseSHA256(policy),
		Sanitization: writeReclaimFixtureFile(t, dir, "sanitization.json", marshalReclaimFixture(t, f.sanitization)),
		Isolation:    writeReclaimFixtureFile(t, dir, "isolation.json", marshalReclaimFixture(t, f.isolation)),
		Rollback:     writeReclaimFixtureFile(t, dir, "rollback.log", []byte("private rollback record")),
	}
	if f.receipt.EvidenceSHA256 == "" {
		f.receipt.EvidenceSHA256 = files.Sanitization.SHA256
	}
	if recovery := f.receipt.Recovery; recovery != nil {
		if recovery.EvidenceSHA256 == "" {
			recovery.EvidenceSHA256 = files.Sanitization.SHA256
		}
		if recovery.IsolationSHA256 == "" {
			recovery.IsolationSHA256 = files.Isolation.SHA256
		}
	}
	payload := marshalReclaimFixture(t, files)
	return payload, ed25519.Sign(private, payload), files
}
