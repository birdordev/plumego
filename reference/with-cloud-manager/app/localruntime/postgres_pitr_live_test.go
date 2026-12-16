package localruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLivePostgresPITRApproval(t *testing.T) {
	profile := os.Getenv("PLUMEGO_POSTGRES_PITR_PROFILE")
	parent := os.Getenv("PLUMEGO_POSTGRES_PITR_TARGETS")
	drift := os.Getenv("PLUMEGO_POSTGRES_PITR_WAL_DRIFT_FILE")
	if profile == "" || parent == "" || drift == "" {
		t.Skip("set the PostgreSQL PITR fixture profile, target parent and disposable WAL drift file")
	}
	ctx := t.Context()
	plan, err := PlanPostgresPITR(ctx, profile)
	if err != nil || !plan.valid() || !plan.renewable() {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	cfg := collectorConfig{PostgresPITR: []string{profile}}
	now := time.Now().UTC()
	op := Operation{OperationInput: OperationInput{ID: "postgres-drill", Plan: plan}, WriteAuthorizedAt: &now}
	target := filepath.Join(parent, plan.Resource)
	deny := func(context.Context) error { return errors.New("approval revoked") }
	allow := func(context.Context) error { return nil }
	if state, dispatched, report, err := postgresPITROperation(ctx, cfg, op, true, deny); state != "" || dispatched || report != nil || err == nil {
		t.Fatal("unapproved recovery was dispatched")
	}
	file, err := os.OpenFile(drift, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := file.WriteString("WAL drift")
	if err := errors.Join(writeErr, file.Close()); err != nil {
		t.Fatal(err)
	}
	if state, dispatched, report, err := postgresPITROperation(ctx, cfg, op, true, allow); state != "" || !dispatched || report != nil || err == nil {
		t.Fatal("changed WAL was accepted")
	}
	if err := os.Remove(drift); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []int{3, 4} {
		var calls int
		revoke := func(call context.Context) error {
			calls++
			if calls < phase {
				return nil
			}
			return deny(call)
		}
		if state, dispatched, report, err := postgresPITROperation(ctx, cfg, op, true, revoke); state != "" || !dispatched || report != nil || calls != phase || err == nil {
			t.Fatalf("revoked publication at grant %d: %q %v %d %v", phase, state, dispatched, calls, err)
		}
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatal("unauthorized recovery target was published")
	}
	driftAfterGrant := breakPITRStageOnFinalGrant(parent, ".pitr-*", "data/postgresql.auto.conf")
	if state, dispatched, report, err := postgresPITROperation(ctx, cfg, op, true, driftAfterGrant); state != "" || !dispatched || report != nil || err == nil || !strings.HasSuffix(err.Error(), "PITR staged recovery seal changed") {
		t.Fatalf("modified stage before publication: %q %v %+v %v", state, dispatched, report, err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatal("modified recovery target was published")
	}
	state, dispatched, report, err := postgresPITROperation(ctx, cfg, op, true, allow)
	if state != "restored" || !dispatched || report == nil || report.Format != 2 || !report.ObjectivesMet || err != nil {
		t.Fatalf("approved recovery: %q %v %+v %v", state, dispatched, report, err)
	}
	if _, err := os.Lstat(filepath.Join(target, "data", "postmaster.pid")); !os.IsNotExist(err) {
		t.Fatal("recovered instance is still running")
	}
	state, dispatched, observed, err := postgresPITROperation(ctx, cfg, op, false, deny)
	if state != "restored" || dispatched || observed == nil || *observed != *report || err != nil {
		t.Fatalf("read-only reconciliation: %q %v %+v", state, dispatched, observed)
	}
	if state, dispatched, report, err := postgresPITROperation(ctx, cfg, op, true, allow); state != "" || dispatched || report != nil || err == nil {
		t.Fatal("repeated request overwrote or started the target")
	}
	relations, err := filepath.Glob(filepath.Join(target, "data", "base", "*", "[0-9]*"))
	if err != nil || len(relations) == 0 {
		t.Fatalf("expected restored data pages: %v", err)
	}
	segments, err := filepath.Glob(filepath.Join(target, "wal", "????????????????????????"))
	if err != nil || len(segments) == 0 {
		t.Fatalf("expected frozen WAL segments: %v", err)
	}
	for _, path := range []string{relations[0], segments[0]} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = file.WriteString("drift")
		if err := errors.Join(err, file.Close()); err != nil {
			t.Fatal(err)
		}
		state, dispatched, report, err := postgresPITROperation(ctx, cfg, op, false, deny)
		if truncateErr := os.Truncate(path, info.Size()); truncateErr != nil {
			t.Fatal(truncateErr)
		}
		if state != "" || dispatched || report != nil || err == nil {
			t.Fatalf("changed data page or WAL passed verification: %s", filepath.Base(path))
		}
		if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
	}
	state, dispatched, observed, err = postgresPITROperation(ctx, cfg, op, false, deny)
	if state != "restored" || dispatched || observed == nil || *observed != *report || err != nil {
		t.Fatalf("unchanged data and WAL could not reconcile: %q %v %+v %v", state, dispatched, observed, err)
	}
	config := filepath.Join(target, "data", "postgresql.auto.conf")
	if err := os.WriteFile(config, []byte("# drift"), 0600); err != nil {
		t.Fatal(err)
	}
	if state, dispatched, report, err := postgresPITROperation(ctx, cfg, op, false, deny); state != "" || dispatched || report != nil || err == nil {
		t.Fatal("modified target passed offline reconciliation")
	}
}

func breakPITRStageOnFinalGrant(parent, pattern, relative string) func(context.Context) error {
	var calls int
	return func(context.Context) error {
		calls++
		if calls != 3 {
			return nil
		}
		matches, err := filepath.Glob(filepath.Join(parent, pattern))
		if err != nil || len(matches) != 1 {
			return errors.Join(errors.New("expected one isolated PITR staging directory"), err)
		}
		return os.WriteFile(filepath.Join(matches[0], relative), []byte("changed during final write authorization"), 0600)
	}
}
