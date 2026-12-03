package cloudtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

type reclaimReleaseArchive struct {
	dir          string
	receipt      operations.BareMetalReclaim
	sanitization map[string]string
	isolation    map[string]string
	rollback     map[string]string
}

func prepareReclaimReleaseArchive(t *testing.T, active operations.BareMetalReclaim) reclaimReleaseArchive {
	t.Helper()
	return prepareReclaimReleaseArchiveIn(t, t.TempDir(), active)
}

func prepareReclaimReleaseArchiveIn(t *testing.T, dir string, active operations.BareMetalReclaim) reclaimReleaseArchive {
	t.Helper()
	return prepareReclaimReleaseArchiveFrom(t, dir, active, *active.ClaimedAt)
}

func prepareReclaimReleaseArchiveFrom(t *testing.T, dir string, active operations.BareMetalReclaim, base time.Time) reclaimReleaseArchive {
	t.Helper()
	a := reclaimReleaseArchive{dir: dir, receipt: active}
	disk := map[string]any{"id": "disk-a", "method": "fixture-approved-method", "verified": true,
		"started_at": base.Add(2 * time.Microsecond), "completed_at": base.Add(3 * time.Microsecond),
		"raw": a.write(t, "disk-a.log", []byte("fixture disk-a verification output"))}
	network := map[string]any{"network": "tenant-net", "blocked": true,
		"from": base.Add(time.Microsecond), "through": base.Add(4 * time.Microsecond),
		"raw": a.write(t, "tenant-net.log", []byte("fixture tenant-net isolation output"))}
	record := func(key string, value map[string]any) []byte {
		return marshalReclaimReleaseJSON(t, map[string]any{"version": 1, "account": active.Account, "site": active.Site,
			"system_id": active.SystemID, "reclaim_id": active.ID, key: []map[string]any{value}})
	}
	a.sanitization = a.write(t, "sanitize.json", record("disks", disk))
	a.isolation = a.write(t, "isolation.json", record("networks", network))
	a.rollback = a.write(t, "rollback.log", []byte("fixture site rollback record"))
	return a
}

func (a reclaimReleaseArchive) write(t *testing.T, name string, raw []byte) map[string]string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(a.dir, name), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	return map[string]string{"path": name, "sha256": hex.EncodeToString(digest[:])}
}

func (a reclaimReleaseArchive) verify(t *testing.T, api, token string) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	revision := strings.Repeat("a", 40)
	policy := a.write(t, "policy.json", marshalReclaimReleaseJSON(t, map[string]any{
		"version": 1, "tenant": "tenant", "project": "project", "api_base": api, "api_revision": revision,
		"reviewer_public_key": hex.EncodeToString(public), "account": a.receipt.Account, "site": a.receipt.Site,
		"reclaim_id": a.receipt.ID, "system_id": a.receipt.SystemID, "ownership_revision": a.receipt.OwnershipRevision,
		"target_project": "other",
		"from":           a.receipt.RequestedAt.Add(-time.Second), "until": time.Now().UTC(),
		"disks":             []map[string]string{{"id": "disk-a", "method": "fixture-approved-method"}},
		"isolated_networks": []string{"tenant-net"},
	}))
	payload := marshalReclaimReleaseJSON(t, map[string]any{"version": 1, "policy_sha256": policy["sha256"],
		"sanitization": a.sanitization, "isolation": a.isolation, "rollback": a.rollback})
	signature := a.write(t, "signature", ed25519.Sign(private, payload))
	transport := inventorySampleTransport(func(req *http.Request) (*http.Response, error) {
		res, err := http.DefaultTransport.RoundTrip(req)
		if res != nil {
			// 测试构建由夹具提供版本头，真实响应正文仍来自 PostgreSQL。
			res.Header.Set(models.BuildRevisionHeader, revision)
		}
		return res, err
	})
	var output bytes.Buffer
	args := []string{"verify-reclaim-release", "tenant", "project", "--policy", filepath.Join(a.dir, policy["path"]),
		"--signature", filepath.Join(a.dir, signature["path"]), "--artifacts", a.dir}
	if err := commands.RunOperationsClient(t.Context(), args, api, token, bytes.NewReader(payload), &output, transport); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Receipt      operations.BareMetalReclaim `json:"receipt"`
		Measurements struct {
			Disks    int `json:"verified_disks"`
			Networks int `json:"isolated_networks"`
		} `json:"measurements"`
	}
	if err := json.Unmarshal(output.Bytes(), &report); err != nil || report.Receipt.ID != a.receipt.ID ||
		report.Receipt.State != "consumed" || report.Receipt.Transfer == nil || report.Receipt.Transfer.TargetProject != "other" ||
		report.Receipt.Transfer.OwnershipRevision != a.receipt.OwnershipRevision+1 ||
		report.Measurements.Disks != 1 || report.Measurements.Networks != 1 {
		t.Fatalf("signed release evidence did not match the consumed PostgreSQL receipt: %+v, %v", report, err)
	}
}

func marshalReclaimReleaseJSON(t *testing.T, record any) []byte {
	t.Helper()
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
