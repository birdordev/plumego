//go:build linux

package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLiveNativeLNMPDatabaseApproval(t *testing.T) {
	profile := os.Getenv("PLUMEGO_NATIVE_LNMP_BOOTSTRAP_TEST_PROFILE")
	if profile == "" {
		t.Skip("set PLUMEGO_NATIVE_LNMP_BOOTSTRAP_TEST_PROFILE in a disposable Linux MySQL fixture")
	}
	ctx := t.Context()
	input, err := loadNativeLNMPDatabase(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := PlanNativeLNMPDatabase(ctx, profile)
	if err != nil || !plan.Valid() {
		t.Fatalf("bootstrap plan: %v", err)
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{input.site.MySQLData, input.site.Password, input.appPassword,
		input.bootstrap.AdminPassword, input.adminPassword} {
		if strings.Contains(string(raw), private) {
			t.Fatal("database plan exposed a private value")
		}
	}
	const operation = "approved-lnmp-bootstrap"
	checkAbsent := func() {
		t.Helper()
		if _, err := os.Lstat(input.site.MySQLData); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("approval failure left a published database: %v", err)
		}
		stages, err := filepath.Glob(filepath.Join(filepath.Dir(input.site.MySQLData), ".lnmp-*"))
		if err != nil || len(stages) != 0 {
			t.Fatalf("approval failure left %d staging directories: %v", len(stages), err)
		}
	}
	for _, path := range []string{input.site.Password, input.bootstrap.AdminPassword} {
		// 原路径换文件和原地改写都必须使旧审批失效，内容保持相同。
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if path == input.site.Password {
			if err := writeBundleFile(path+".replacement", data); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path+".replacement", path); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		_, sent, err := ExecuteNativeLNMPDatabase(ctx, profile, operation, plan, func(context.Context) error {
			t.Fatal("stale credential generation reached authorization")
			return errLNMPDatabase
		})
		if sent || !errors.Is(err, errLNMPDatabase) {
			t.Fatalf("stale generation accepted: %v", err)
		}
		checkAbsent()
		next, err := PlanNativeLNMPDatabase(ctx, profile)
		if err != nil || next.SHA256 == plan.SHA256 || next.TargetSHA256 != plan.TargetSHA256 {
			t.Fatalf("invalid refreshed generation: %v", err)
		}
		plan = next
	}
	denied := errors.New("fixture authorization revoked")
	_, dispatched, err := ExecuteNativeLNMPDatabase(ctx, profile, operation, plan, func(context.Context) error { return denied })
	if dispatched || !errors.Is(err, denied) {
		t.Fatalf("initial authorization denial: dispatched=%v, %v", dispatched, err)
	}
	checkAbsent()
	calls := 0
	_, dispatched, err = ExecuteNativeLNMPDatabase(ctx, profile, operation, plan, func(context.Context) error {
		calls++
		if calls == 2 {
			return denied
		}
		return nil
	})
	if !dispatched || calls != 2 || !errors.Is(err, denied) {
		t.Fatalf("final publication denial: dispatched=%v, %d calls, %v", dispatched, calls, err)
	}
	checkAbsent()
	calls = 0
	evidence, dispatched, err := ExecuteNativeLNMPDatabase(ctx, profile, operation, plan, func(context.Context) error {
		calls++
		return nil
	})
	if err != nil || !dispatched || calls != 2 {
		t.Fatalf("approved bootstrap: dispatched=%v, %d calls, %v", dispatched, calls, err)
	}
	observed, err := ObserveNativeLNMPDatabase(ctx, profile, operation, plan.SHA256)
	if err != nil || observed != evidence {
		t.Fatalf("read-only evidence was not recovered: %v", err)
	}
	if _, err := ObserveNativeLNMPDatabase(ctx, profile, "unrelated-operation", plan.SHA256); err == nil {
		t.Fatal("reused evidence from a different operation")
	}
	if _, err := PlanNativeLNMPDatabase(ctx, profile); err == nil {
		t.Fatal("prepared another operation against an initialized destination")
	}
	marker := filepath.Join(input.site.MySQLData, nativeLNMPDatabaseEvidenceFile)
	original, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	var changed lnmpInitializationMarker
	if err := json.Unmarshal(original, &changed); err != nil {
		t.Fatal(err)
	}
	changed.CredentialGeneration = sum([]byte("unrelated"))
	tampered, err := json.Marshal(changed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, tampered, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ObserveNativeLNMPDatabase(ctx, profile, operation, plan.SHA256); err == nil {
		t.Fatal("accepted a changed marker generation")
	}
	// 旧格式只可读回，不能作为新操作的授权。
	input.credentialGeneration = ""
	legacy, err := input.plan()
	if err != nil {
		t.Fatal(err)
	}
	old := evidence
	old.PlanSHA256 = legacy.SHA256
	archived, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, archived, 0600); err != nil {
		t.Fatal(err)
	}
	if recovered, err := ObserveNativeLNMPDatabase(ctx, profile, operation, legacy.SHA256); err != nil || recovered != old {
		t.Fatalf("legacy observation: %v", err)
	}
	if _, err := ObserveNativeLNMPDatabase(ctx, profile, operation, plan.SHA256); err == nil {
		t.Fatal("accepted downgraded marker")
	}
	if err := os.WriteFile(marker, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(marker, input.uid, input.gid); err != nil {
		t.Fatal(err)
	}
	if _, err := ObserveNativeLNMPDatabase(ctx, profile, operation, plan.SHA256); err == nil {
		t.Fatal("accepted a service-owned initialization marker")
	}
}
