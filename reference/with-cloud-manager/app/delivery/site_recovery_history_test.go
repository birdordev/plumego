//go:build linux || darwin

package delivery

import (
	"os"
	"path/filepath"
	"testing"
)

func TestArchivedRecoveryRecordIsOnlyForReadback(t *testing.T) {
	fixture := prepareRecoveryPointFixture(t)
	ctx := t.Context()
	point, err := RecordSiteRecoveryPoint(ctx, fixture.input)
	if err != nil {
		t.Fatal(err)
	}
	archive := fixture.profile.Repository
	if _, err := RetireSiteRecoveryPoint(ctx, archive, point.Point.ID, point.SHA256); err != nil {
		t.Fatal(err)
	}
	profile := SiteRecoveryDrillProfile{Repository: archive, PointID: point.Point.ID, PointSHA256: point.SHA256}
	if _, err := loadDrillRecoveryPoint(ctx, profile, verifyRecoveryPayloads); err == nil {
		t.Fatal("archived point accepted for a new preflight")
	}
	if _, err := loadDrillRecoveryPoint(ctx, profile, activeRecoveryPoint); err == nil {
		t.Fatal("archived point accepted for a new write")
	}
	if found, err := loadDrillRecoveryPoint(ctx, profile, readRecoveryHistory); err != nil || found.SHA256 != point.SHA256 {
		t.Fatalf("missing historical recovery evidence: %v", err)
	}
	altered := profile
	altered.PointSHA256 = sum([]byte("different recovery point"))
	if _, err := loadDrillRecoveryPoint(ctx, altered, readRecoveryHistory); err == nil {
		t.Fatal("archived point accepted with a different approval digest")
	}
	active := filepath.Join(archive, recoveryPointDirectory, point.Point.ID+".json")
	if err := os.WriteFile(active, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadDrillRecoveryPoint(ctx, profile, readRecoveryHistory); err == nil {
		t.Fatal("corrupt active point was hidden by archived metadata")
	}
}
