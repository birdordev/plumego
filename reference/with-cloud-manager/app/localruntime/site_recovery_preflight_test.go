package localruntime

import (
	"encoding/json"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestSiteRecoveryPreflightBindsCatalogGenerationAndSummary(t *testing.T) {
	t.Parallel()
	artifact, baseline, generation := digest([]byte("artifact")), digest([]byte("baseline")), digest([]byte("generation"))
	plan, err := SiteRecoveryDrillOperationPlan(delivery.SiteRecoveryDrillPlan{
		RestoreIntent: delivery.RestoreIntent{Name: "site", Version: "v1", ArtifactSHA256: artifact, BaselineSHA256: baseline,
			SHA256: delivery.SiteRecoveryConsoleFingerprint(artifact, baseline, generation)},
		Summary: delivery.SiteRecoveryDrillSummary{PointID: "backup", PointSHA256: digest([]byte("point")),
			FailureAt: time.Unix(1000, 0).UTC(), MaxRPOMS: 1000, MaxRTOMS: 2000, CatalogGeneration: generation},
	})
	if err != nil || !plan.valid() {
		t.Fatalf("invalid fixture approval: %v", err)
	}
	target, bound := plan.siteRecoveryCatalogTarget()
	key := target.ConsoleKey()
	catalog := siteRecoveryTargets{key: target}
	raw, err := json.Marshal(catalog)
	var roundTrip siteRecoveryTargets
	if err != nil || json.Unmarshal(raw, &roundTrip) != nil || !bound || !roundTrip.valid() {
		t.Fatalf("invalid site recovery catalog: %v", err)
	}
	request := siteRecoveryPreflightInput{ID: "00000000-0000-4000-8000-000000000171", Profile: key, Generation: generation}
	if !request.matches(roundTrip) || !request.matchesCatalogPlan(roundTrip, plan) {
		t.Fatal("enrolled approval did not match the published catalog")
	}
	target.Recovery.MaxRTOMS++
	if request.matchesCatalogPlan(siteRecoveryTargets{key: target}, plan) ||
		request.matchesCatalogPlan(siteRecoveryTargets{}, plan) {
		t.Fatal("approved an altered or withdrawn catalog entry")
	}
}
