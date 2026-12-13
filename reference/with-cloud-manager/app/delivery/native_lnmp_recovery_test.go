package delivery

import (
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
