//go:build linux || darwin

package delivery

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProtectionAuditReadback(t *testing.T) {
	status := protectionStatusFixturePath(t, "nightly")
	dir := filepath.Dir(status)
	auditFile := filepath.Join(dir, protectionAuditName(status))
	running := ProtectionAudit{Schedule: "nightly", State: "running", CheckedAt: time.Now().UTC()}
	writeRepositoryFixtureJSON(t, auditFile, running)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()
	lock, err := lockDeliveryFile(t.Context(), root, protectionLockName(filepath.Base(auditFile)), errProtectionStatus)
	if err != nil {
		t.Fatal(err)
	}
	current, err := ReadProtectionAudit(status, "nightly")
	if err := errors.Join(err, lock.Close()); err != nil || current != running {
		t.Fatalf("运行中检查被误判 %+v %v", current, err)
	}
	if _, err := ReadProtectionAudit(status, "nightly"); !errors.Is(err, errProtectionStatus) {
		t.Fatalf("已释放的检查仍在运行 %v", err)
	}
	for _, usage := range []ProtectionAuditUsage{
		{Published: math.MaxInt64, Staged: 1},
		{Retention: true, Protected: 1},
		{Snapshots: 2, Protected: 1, Candidates: 2, Retention: true},
		{Snapshots: 1, Unresolved: 1},
		{Snapshots: 1, Staged: -1},
	} {
		report := ProtectionAudit{Schedule: "nightly", State: "complete", CheckedAt: running.CheckedAt, Usage: &usage}
		writeRepositoryFixtureJSON(t, auditFile, report)
		if _, err := ReadProtectionAudit(status, "nightly"); err == nil {
			t.Fatalf("错误统计被接收 %+v", usage)
		}
	}
}

func TestProtectionAuditWithoutRetention(t *testing.T) {
	root := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1, MaxSnapshots: 2})
	if _, err := createRepositoryFixture(t.Context(), root, SnapshotManifest{ID: "site", Source: "site", Engine: "website-files"}, "payload"); err != nil {
		t.Fatal(err)
	}
	usage, err := auditRepository(t.Context(), root)
	if err != nil || usage.Snapshots != 1 || usage.MaxSnapshots != 2 || usage.Retention || usage.Published != 7 {
		t.Fatalf("容量统计错误 %+v %v", usage, err)
	}
}
