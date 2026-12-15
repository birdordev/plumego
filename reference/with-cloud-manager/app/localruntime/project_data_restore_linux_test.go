package localruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func verifyApprovedProjectDataRestore(t *testing.T, ctx context.Context, cfg collectorConfig, project, repo, source, endpoint string,
	snapshot delivery.ProjectDataBackupEvidence,
) {
	t.Helper()
	profile := cfg.ProjectDataBackups[0]
	profile.RestoreDirectory = filepath.Join(filepath.Dir(repo), "approved-restore")
	if err := os.Mkdir(profile.RestoreDirectory, 0700); err != nil {
		t.Fatal(err)
	}
	cfg.ProjectDataBackups[0] = profile
	target, err := describeProjectDataRestoreTarget(ctx, cfg, profile)
	if err != nil {
		t.Fatal(err)
	}
	targets, _, err := describeProjectReleaseCatalog(ctx, cfg)
	if err != nil || targets[target.key()] != target {
		t.Fatalf("restore target after data reclamation: %v", err)
	}
	input := projectDataRestoreInput{Source: projectDataReclaimSource{Operation: "00000000-0000-4000-8000-000000000089", Snapshot: snapshot},
		ReferenceAt: time.Now().UTC()}
	if _, err := prepareProjectDataRestore(ctx, cfg, profile, target, "old-reference",
		projectDataRestoreInput{Source: input.Source, ReferenceAt: input.ReferenceAt.AddDate(0, 0, -1)}); err == nil {
		t.Fatal("snapshot newer than the declared recovery point was accepted")
	}
	prepare := func(id string) Operation {
		t.Helper()
		plan, err := prepareProjectDataRestore(ctx, cfg, profile, target, id, input)
		if err != nil {
			t.Fatal(err)
		}
		preflight := projectReleasePreflightInput{ID: id, Profile: target.key(), Generation: target.Generation, DataRestore: &input}
		if !preflight.valid() || !preflight.matchesCatalogPlan(targets, *plan) {
			t.Fatal("restore plan did not match the preflight")
		}
		return Operation{OperationInput: OperationInput{ID: id, Plan: *plan}}
	}
	rejected := prepare("00000000-0000-4000-8000-000000000092")
	revoked := errors.New("write authorization revoked")
	calls := 0
	state, sent, proof, err := projectDataRestoreOperation(ctx, cfg, rejected, true, func(ctx context.Context) error {
		calls++
		if calls == 2 {
			return revoked
		}
		return ctx.Err()
	})
	if state != "" || !sent || proof != nil || !errors.Is(err, revoked) || calls != 2 {
		t.Fatalf("restore ignored revocation before publication: %q %t %+v %v", state, sent, proof, err)
	}
	rejectedAt := time.Now()
	rejected.WriteAuthorizedAt = &rejectedAt
	if state, sent, proof, err := projectDataRestoreOperation(ctx, cfg, rejected, false, nil); state != projectDataRestoreNotPublished ||
		sent || proof != nil || err != nil {
		t.Fatalf("missing publication observation: %q %t %+v %v", state, sent, proof, err)
	}
	if entries, err := os.ReadDir(profile.RestoreDirectory); err != nil || len(entries) != 0 {
		t.Fatalf("revoked restore left output: %v %v", entries, err)
	}
	approved := prepare("00000000-0000-4000-8000-000000000093")
	calls = 0
	state, sent, proof, err = projectDataRestoreOperation(ctx, cfg, approved, true, func(ctx context.Context) error {
		calls++
		return ctx.Err()
	})
	if state != projectDataRestored || !sent || proof == nil || err != nil || calls != 2 ||
		!approved.Plan.acceptsReceipt(OperationReceipt{SHA256: approved.Plan.SHA256, Status: operationSucceeded, State: state, ProjectDataRestore: proof}) {
		t.Fatalf("restore failed: %q %t %+v %v", state, sent, proof, err)
	}
	if _, err := os.Lstat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore wrote into the original project: %v", err)
	}
	data := filepath.Join(profile.RestoreDirectory, proof.Bundle, "data")
	for path, want := range map[string]string{"version": "v1", ".application-state": string([]byte{0, 1, 255, 3})} {
		body, err := os.ReadFile(filepath.Join(data, path))
		if err != nil || string(body) != want {
			t.Fatalf("restored data %s: %q %v", path, body, err)
		}
	}
	now := time.Now()
	approved.WriteAuthorizedAt = &now
	if state, sent, observed, err := projectDataRestoreOperation(ctx, cfg, approved, false, nil); state != projectDataRestored ||
		sent || observed == nil || *observed != *proof || err != nil {
		t.Fatalf("restore did not reconcile: %q %t %+v %v", state, sent, observed, err)
	}
	if export := os.Getenv("CMP_TEST_PROJECT_DATA_RESTORE_FIXTURE"); export != "" {
		writeProjectWebJSON(t, export, map[string]any{"plan": approved.Plan, "proof": proof})
	}
	verifyProjectDataSeed(t, ctx, cfg, project, endpoint, *proof)
	if err := os.WriteFile(filepath.Join(data, "version"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if state, _, evidence, err := projectDataRestoreOperation(ctx, cfg, approved, false, nil); state != "" || evidence != nil || err == nil {
		t.Fatalf("modified restore was accepted in readback: %q %+v %v", state, evidence, err)
	}
}
