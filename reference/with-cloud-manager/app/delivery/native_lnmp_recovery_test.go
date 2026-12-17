package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeRecoveryPointRequiresThreePinnedArtifacts(t *testing.T) {
	moment := time.Now().UTC()
	digest := strings.Repeat("a", 64)
	makeArtifact := func(id, engine, engineID, database string) RecoveryArtifact {
		return RecoveryArtifact{ManifestSHA256: digest, Manifest: SnapshotManifest{
			Version: 1, ID: id, Engine: engine, EngineID: engineID, Source: "native-site",
			Database: database, Bytes: 20, SHA256: digest, CreatedAt: moment,
		}}
	}
	point := SiteRecoveryPoint{Version: 2, ID: "recovery", SourcePort: 18080,
		WindowStart: moment.Add(-time.Minute), WindowEnd: moment.Add(time.Minute),
		Files:    makeArtifact("files", "website-files", "", ""),
		Database: makeArtifact("db", nativeLNMPMySQLEngine, "da596244-c588-4fc4-97d5-eb7cb786aa13", "fixture"),
		NativeLNMP: &NativeLNMPRecoverySource{
			Name: "native-site", Version: "v1", HostSHA256: digest, ReleaseSHA256: digest, MySQLSHA256: digest,
			Configuration: makeArtifact("config", nativeLNMPConfigEngine, digest, ""),
		},
	}
	if !point.valid() || len(point.artifacts()) != 3 {
		t.Fatal("valid native point did not include the configuration in its protected artifacts")
	}
	for _, tc := range []struct {
		name   string
		change func(*SiteRecoveryPoint)
	}{
		{"missing configuration", func(p *SiteRecoveryPoint) { p.NativeLNMP.Configuration = RecoveryArtifact{} }},
		{"duplicate snapshot", func(p *SiteRecoveryPoint) { p.NativeLNMP.Configuration.Manifest.ID = p.Files.Manifest.ID }},
		{"wrong host", func(p *SiteRecoveryPoint) { p.NativeLNMP.Configuration.Manifest.EngineID = strings.Repeat("b", 64) }},
		{"wrong database kind", func(p *SiteRecoveryPoint) { p.Database.Manifest.Engine = "mysql" }},
		{"outside window", func(p *SiteRecoveryPoint) { p.Database.Manifest.CreatedAt = p.WindowStart.Add(-time.Second) }},
		{"ambiguous source", func(p *SiteRecoveryPoint) { p.ComposeSHA256 = digest }},
		{"old format", func(p *SiteRecoveryPoint) { p.Version = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trial := point
			native := *point.NativeLNMP
			trial.NativeLNMP = &native
			tc.change(&trial)
			if trial.valid() {
				t.Fatal("native point accepted inconsistent recovery evidence")
			}
		})
	}
}

func TestNativeRecoveryWebsiteSeal(t *testing.T) {
	dir := t.TempDir()
	for _, subdir := range []string{"data", "socket", "website", "website/css", "website/empty"} {
		if err := os.Mkdir(filepath.Join(dir, subdir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(dir, "website/css/style.css")
	if err := os.WriteFile(file, []byte("blue"), 0600); err != nil {
		t.Fatal(err)
	}
	d := siteRecoveryDrill{}
	expected := recoveryFileTree{
		"css":           {directory: true},
		"empty":         {directory: true},
		"css/style.css": {size: 4, digest: sum([]byte("blue"))},
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	tree := make(recoveryFileTree)
	_, sealErr := nativeRecoverySeal(t.Context(), root, true, tree)
	if err := errors.Join(sealErr, root.Close()); err != nil {
		t.Fatal(err)
	}
	digest, err := expected.digest(d.fileSpec().domain)
	if err != nil {
		t.Fatal(err)
	}
	if actual, err := tree.digest(d.fileSpec().domain); err != nil || actual != digest {
		t.Fatalf("目录摘要不符 %v", err)
	}
	reject := func() {
		t.Helper()
		_, err := d.publishNative(t.Context(), dir, "test", digest, func(context.Context) error { t.Fatal("目录变化后仍申请发布"); return nil })
		var phase *OperationPhaseError
		if !errors.As(err, &phase) || phase.Phase != "website" || !errors.Is(err, errRecoveryDrill) {
			t.Fatalf("应在网站比对阶段失败 %v", err)
		}
		if _, err := os.Lstat(filepath.Join(dir, recoveryDrillReportFile)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("生成了错误回执 %v", err)
		}
	}
	if err := os.WriteFile(file, []byte("pink"), 0600); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.WriteFile(file, []byte("blue"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "website/empty")); err != nil {
		t.Fatal(err)
	}
	reject()
}
