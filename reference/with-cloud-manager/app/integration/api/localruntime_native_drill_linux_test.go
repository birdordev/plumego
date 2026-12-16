//go:build linux

package apitest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

func TestNativeDrill(t *testing.T) {
	binary := os.Getenv("CMP_TEST_NATIVE_DELIVERY_BINARY")
	if binary == "" {
		t.Skip("requires the delivery test binary and isolated MySQL 8")
	}
	if !filepath.IsAbs(binary) || os.Geteuid() == 0 || os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" {
		t.Fatal("use an unprivileged account, an absolute delivery test binary path and a disposable PostgreSQL database")
	}
	for _, scenario := range []string{"met", "missed"} {
		t.Run(scenario, func(t *testing.T) {
			base := filepath.Join(t.TempDir(), "src")
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "-test.run=^TestPrepareNativeRecoveryPoint$", "-test.timeout=55s")
			cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/bin", "TMPDIR=" + os.TempDir(), "CMP_TEST_NATIVE_POINT_DIR=" + base}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("prepare isolated point: %v: %s", err, out)
			}
			path := filepath.Join(base, "profile.json")
			var profile delivery.SiteRecoveryDrillProfile
			if err := delivery.DecodeFile(path, &profile); err != nil {
				t.Fatal(err)
			}
			if scenario == "missed" {
				profile.MaxRPOMillis = new(int64)
				setSiteRecoveryEnrollment(t, path, profile, true)
			}
			plan, err := delivery.PlanSiteRecoveryDrill(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			if plan.Summary.Mode != delivery.NativeRecoveryDrillMode || plan.Summary.CatalogGeneration == "" {
				t.Fatal("expected enrolled native recovery")
			}
			op, err := localruntime.SiteRecoveryDrillOperationPlan(plan)
			if err != nil {
				t.Fatal(err)
			}
			input := localruntime.OperationInput{ID: "00000000-0000-4000-8000-000000000178", Plan: op}
			file := filepath.Join(base, "plan.json")
			if err := os.WriteFile(file, []byte(workspaceJSON(t, input)), 0600); err != nil {
				t.Fatal(err)
			}
			runSiteRecoveryDrillAcceptance(t, siteRecoveryDrillFixture{Profile: path, Plan: file, ObjectivesMet: scenario == "met", loseReceipt: true})
		})
	}
}
