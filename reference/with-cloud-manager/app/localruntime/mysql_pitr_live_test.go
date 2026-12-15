package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveMySQLPITRApproval(t *testing.T) {
	profile := os.Getenv("PLUMEGO_MYSQL_PITR_PROFILE")
	if profile == "" {
		t.Skip("set a disposable MySQL PITR approval profile")
	}
	ctx := t.Context()
	plan, err := PlanMySQLPITR(ctx, profile)
	if err != nil || !plan.valid() || !plan.renewable() {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	var source delivery.MySQLPITRApprovalProfile
	if err := delivery.DecodeFile(profile, &source); err != nil || len(source.Restore.Logs) < 2 {
		t.Fatalf("fixture requires two archived logs: %v", err)
	}
	target := source.Restore.Destination
	source.Restore.StopPosition--
	invalid, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	invalidPath := filepath.Join(t.TempDir(), "invalid.json")
	if err := os.WriteFile(invalidPath, invalid, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := PlanMySQLPITR(ctx, invalidPath); err == nil {
		t.Fatal("a position inside an XID event was accepted")
	}
	cfg := collectorConfig{MySQLPITR: []string{profile}}
	now := time.Now().UTC()
	op := Operation{OperationInput: OperationInput{ID: "mysql-drill", Plan: plan}, WriteAuthorizedAt: &now}
	deny := func(context.Context) error { return errors.New("approval revoked") }
	allow := func(context.Context) error { return nil }
	if state, dispatched, report, err := mysqlPITROperation(ctx, cfg, op, true, deny); state != "" || dispatched || report != nil || err == nil {
		t.Fatal("unapproved recovery was dispatched")
	}
	var calls int
	revoke := func(call context.Context) error {
		calls++
		if calls < 3 {
			return nil
		}
		return deny(call)
	}
	if state, dispatched, report, err := mysqlPITROperation(ctx, cfg, op, true, revoke); state != "" || !dispatched || report != nil || calls != 3 || err == nil {
		t.Fatalf("revoked publication: %q %v %d", state, dispatched, calls)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatal("unauthorized recovery target was published")
	}
	driftAfterGrant := breakPITRStageOnFinalGrant(filepath.Dir(target), ".mysql-pitr-*", "recovery-report.json")
	if state, dispatched, report, err := mysqlPITROperation(ctx, cfg, op, true, driftAfterGrant); state != "" || !dispatched || report != nil || err == nil || !strings.HasSuffix(err.Error(), "PITR staged receipt changed") {
		t.Fatalf("modified receipt before publication: %q %v %+v %v", state, dispatched, report, err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatal("target with a modified receipt was published")
	}
	state, dispatched, report, err := mysqlPITROperation(ctx, cfg, op, true, allow)
	if state != "restored" || !dispatched || report == nil || !report.ObjectivesMet || err != nil {
		t.Fatalf("approved recovery: %q %v %+v %v", state, dispatched, report, err)
	}
	if _, err := os.Lstat(filepath.Join(target, "socket", "mysql.pid")); !os.IsNotExist(err) {
		t.Fatal("recovered instance is still running")
	}
	state, dispatched, observed, err := mysqlPITROperation(ctx, cfg, op, false, deny)
	if state != "restored" || dispatched || observed == nil || *observed != *report || err != nil {
		t.Fatalf("read-only reconciliation: %q %v %+v", state, dispatched, observed)
	}
	if state, dispatched, report, err := mysqlPITROperation(ctx, cfg, op, true, allow); state != "" || dispatched || report != nil || err == nil {
		t.Fatal("repeated request overwrote or started the target")
	}
	replay := filepath.Join(target, "replay-receipt.json")
	correct, err := os.ReadFile(replay)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(replay, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if state, dispatched, report, err := mysqlPITROperation(ctx, cfg, op, false, deny); state != "" || dispatched || report != nil || err == nil {
		t.Fatal("modified target passed offline reconciliation")
	}
	if err := os.WriteFile(replay, correct, 0600); err != nil {
		t.Fatal(err)
	}
}
