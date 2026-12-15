package localruntime

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestSiteRecoveryProtectionDeadlineDoesNotInvalidateHistory(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC().Truncate(time.Second)
	for _, tc := range []struct {
		name  string
		until time.Time
		want  error
	}{
		{"legacy", time.Time{}, nil},
		{"future", now.Add(time.Hour), nil},
		{"elapsed", now.Add(-time.Hour), ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := SiteRecoveryDrillOperationPlan(delivery.SiteRecoveryDrillPlan{
				RestoreIntent: delivery.RestoreIntent{Name: "site", Version: "v1", ArtifactSHA256: digest([]byte("artifact")),
					BaselineSHA256: digest([]byte("baseline")), SHA256: digest([]byte("plan"))},
				Summary: delivery.SiteRecoveryDrillSummary{PointID: "backup", PointSHA256: digest([]byte("point")),
					FailureAt: now.Add(-2 * time.Hour), ProtectUntil: tc.until, MaxRTOMS: 1000},
			})
			if err != nil || !plan.valid() {
				t.Fatalf("historical operation did not parse: %v", err)
			}
			if err := checkSiteRecoveryProtection(plan); !errors.Is(err, tc.want) {
				t.Fatalf("approval protection check: got %v, want %v", err, tc.want)
			}
		})
	}
}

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
