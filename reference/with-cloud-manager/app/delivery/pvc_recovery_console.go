package delivery

import (
	"context"
	"encoding/json"
	"strings"
)

type PVCRecoveryTarget struct {
	Target       PVCFileClaim `json:"target"`
	Name         string       `json:"name"`
	BackupID     string       `json:"backup_id"`
	NewDirectory string       `json:"new_directory"`
	Generation   string       `json:"generation"`
}

func (t PVCRecoveryTarget) ConsoleKey() string {
	return sum([]byte(strings.Join([]string{"pvc-recovery-console-v1", t.Target.ClusterUID,
		t.Target.Namespace, t.Target.Claim, t.Target.UID, t.NewDirectory}, "\x00")))
}

func (t PVCRecoveryTarget) Valid() bool {
	return t.Target.valid() && namePattern.MatchString(t.Name) && namePattern.MatchString(t.BackupID) &&
		namePattern.MatchString(t.NewDirectory) && hexDigestPattern.MatchString(t.Generation)
}

func (p PVCRecoveryPlan) ConsoleTarget() PVCRecoveryTarget {
	return PVCRecoveryTarget{Target: p.Target, Name: p.Name, BackupID: p.BackupID,
		NewDirectory: p.NewDirectory, Generation: p.CatalogGeneration}
}

func (p PVCRecoveryPlan) catalogGeneration() (string, error) {
	p.CatalogGeneration = ""
	p.ArchiveVerified = false
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return sum(append([]byte("pvc-recovery-generation-v1\x00"), raw...)), nil
}

func (p PVCRecoveryPlan) validCatalogGeneration() bool {
	if p.CatalogGeneration == "" {
		return true
	}
	generation, err := p.catalogGeneration()
	return err == nil && p.CatalogGeneration == generation
}

func DescribePVCRecoveryTarget(path string) (*PVCRecoveryTarget, error) {
	var profile PVCFileProfile
	if err := readPVCFileProfile(path, &profile); err != nil || !profile.ConsoleRecovery {
		return nil, err
	}
	plan, _, err := profile.recoveryPlan(true)
	if err != nil {
		return nil, err
	}
	target := plan.ConsoleTarget()
	return &target, nil
}

func PlanConsolePVCRecovery(ctx context.Context, profile string) (PVCRecoveryPlan, error) {
	return planPVCRecovery(ctx, profile, true)
}
