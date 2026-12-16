//go:build linux || darwin

package delivery

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecoveryPointProtectionSurvivesReopenAndCannotBeShortened(t *testing.T) {
	fixture := prepareRecoveryPointFixture(t)
	point, err := RecordSiteRecoveryPoint(t.Context(), fixture.input)
	if err != nil {
		t.Fatal(err)
	}
	root := fixture.profile.Repository
	id := point.Point.ID
	base := time.Now().UTC().Truncate(time.Second)
	until := base.Add(48 * time.Hour)
	later := until.Add(24 * time.Hour)
	for _, deadline := range []time.Time{until, until, later, until} {
		func() {
			repo, err := openRecoveryRepository(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := repo.closeChecked(); err != nil {
					t.Error(err)
				}
			}()
			if err := repo.holdRecoveryPoint(t.Context(), id, point.SHA256, deadline); err != nil {
				t.Fatal(err)
			}
		}()
		if _, err := RetireSiteRecoveryPoint(t.Context(), root, id, point.SHA256); !errors.Is(err, ErrRecoveryPointHeld) {
			t.Fatalf("protected point could be unpinned: %v", err)
		}
	}
	path := filepath.Join(root, recoveryPointDirectory, recoveryPointHoldPrefix+id+".json")
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var held recoveryPointHold
	if err := json.Unmarshal(content, &held); err != nil || !held.ProtectUntil.Equal(later) {
		t.Fatalf("retry shortened recovery protection: %+v %v", held, err)
	}
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := RetireSiteRecoveryPoint(t.Context(), root, id, point.SHA256); !errors.Is(err, errSiteRecoveryPoint) {
		t.Fatalf("corrupt protection was ignored: %v", err)
	}
	if _, err := VerifySiteRecoveryPoint(t.Context(), root, id, point.SHA256); err != nil {
		t.Fatalf("failed release compromised the restore point: %v", err)
	}
	held.ProtectUntil = base.Add(-time.Hour)
	expired, err := json.Marshal(held)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, expired, 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := RetireSiteRecoveryPoint(t.Context(), root, id, point.SHA256); err != nil {
			t.Fatalf("expired protection did not allow explicit release: %v", err)
		}
	}
}
