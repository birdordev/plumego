package fleet

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFleetBackupIdentityAndTamper(t *testing.T) {
	p := testPlan()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("sample"), 512)
	header := Backup{
		Fleet: p.ID, Site: p.Site, Server: p.Nodes[0].Name, ServerID: p.Nodes[0].SystemID,
		ClusterUID: "uid-test", Version: p.Version, SHA256: digest(data), Bytes: int64(len(data)), CapturedAt: time.Now(),
	}
	raw, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	for path, payload := range map[string][]byte{"manifest.json": raw, "snapshot": data} {
		if err := os.WriteFile(filepath.Join(dir, path), payload, 0600); err != nil {
			t.Fatal(err)
		}
	}
	result, snapshot, err := ReadBackup(p, dir)
	if err != nil || result.SHA256 != header.SHA256 {
		t.Fatalf("backup not verified: %+v %v", result, err)
	}
	snapshot.Close()
	recovery := Recovery{PlanSHA256: p.digest(), SnapshotSHA256: result.SHA256, Address: p.Nodes[1].Address,
		SystemID: "abcd1234-ab01-412a-9f9f-000000000120", Binary: Release{p.Version, p.BinarySHA256}}
	if err := recovery.Validate(p, result); err == nil {
		t.Fatal("source node accepted as recovery target")
	}
	recovery.Address = "192.168.99.15"
	if err := recovery.Validate(p, result); err != nil {
		t.Fatal(err)
	}
	data[0] ^= 1
	if err := os.WriteFile(filepath.Join(dir, "snapshot"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, snapshot, err := ReadBackup(p, dir); err == nil {
		snapshot.Close()
		t.Fatal("modified snapshot accepted")
	}
}

func TestFleetUpgradeChangeBinding(t *testing.T) {
	p := testPlan()
	u := Upgrade{
		PlanSHA256: p.digest(), SnapshotSHA256: strings.Repeat("b", 64), Node: p.Nodes[0].Name, Drain: "approved",
		From: Release{p.Version, p.BinarySHA256}, Target: Release{"v1.34.12+k3s1", strings.Repeat("c", 64)},
	}
	if err := u.Validate(p); err != nil {
		t.Fatal(err)
	}
	approved := u.Digest()
	replacementBaseline := p
	replacementBaseline.Version, replacementBaseline.BinarySHA256 = u.Target.Version, u.Target.SHA256
	if p.nodeOwner(p.Nodes[0]) != replacementBaseline.nodeOwner(replacementBaseline.Nodes[0]) {
		t.Fatal("updating release baseline changed installed node ownership")
	}
	u.Node = p.Nodes[1].Name
	if approved == u.Digest() {
		t.Fatal("approval reused for another target")
	}
	u.Target.Version = "v1.36.0+k3s1"
	if err := u.Validate(p); err == nil {
		t.Fatal("minor-version skip accepted")
	}
	u.Target.Version = "v1.34.9+k3s1"
	if err := u.Validate(p); err == nil {
		t.Fatal("version downgrade accepted")
	}
}
