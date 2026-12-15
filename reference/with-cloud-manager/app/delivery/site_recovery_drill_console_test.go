package delivery

import (
	"testing"
	"time"
)

func TestNativeSiteRecoveryConsoleBindingAfterEnrollmentWithdrawal(t *testing.T) {
	t.Parallel()
	rpo := int64(1000)
	profile := SiteRecoveryDrillProfile{Name: "isolated-site", Version: "v1", PointID: "site-backup",
		PointSHA256: sum([]byte("backup")), FailureAt: time.Unix(1000, 0).UTC(), MaxRPOMillis: &rpo,
		MaxRTOMillis: 2000, NativeMySQL: &NativeRecoveryMySQL{}, ConsoleRecovery: true}
	intent := RestoreIntent{Name: profile.Name, Version: profile.Version, ArtifactSHA256: sum([]byte("profile")),
		BaselineSHA256: sum([]byte("target")), SHA256: sum([]byte("legacy-plan"))}
	drill := siteRecoveryDrill{profile: profile, approval: intent}
	plan, err := drill.approvedPlan(true, true)
	if err != nil || !plan.ConsoleTarget().Valid() || plan.Summary.Mode != NativeRecoveryDrillMode ||
		plan.SHA256 == intent.SHA256 {
		t.Fatalf("invalid native console approval: %+v, %v", plan, err)
	}
	if _, err := drill.approvedPlan(false, true); err == nil {
		t.Fatal("imported legacy plan bypassed console enrollment")
	}
	drill.profile.ConsoleRecovery = false
	if _, err := drill.approvedPlan(true, true); err == nil {
		t.Fatal("withdrawn enrollment still authorized new recovery writes")
	}
	observed, err := drill.approvedPlan(true, false)
	if err != nil || observed != plan {
		t.Fatalf("withdrawal invalidated the existing recovery witness: %+v, %v", observed, err)
	}
	legacy, err := drill.approvedPlan(false, true)
	if err != nil || legacy.SHA256 != intent.SHA256 || legacy.Summary.CatalogGeneration != "" {
		t.Fatalf("changed legacy import contract: %+v, %v", legacy, err)
	}
}
