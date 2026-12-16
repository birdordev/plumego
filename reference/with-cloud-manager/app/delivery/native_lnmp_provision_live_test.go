//go:build linux

package delivery

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestLiveNativeLNMPProvisionResume(t *testing.T) {
	profile := os.Getenv("PLUMEGO_LNMP_PROVISION_TEST_PROFILE")
	if profile == "" {
		t.Skip("set PLUMEGO_LNMP_PROVISION_TEST_PROFILE in an isolated Ubuntu APT and MySQL fixture")
	}
	ctx := t.Context()
	site, err := loadNativeLNMPProvision(profile)
	if err != nil {
		t.Fatal(err)
	}
	const operation = "provision-resume-fixture"
	plan, err := PlanNativeLNMPProvision(ctx, profile)
	if err != nil || !plan.Valid() || plan.Packages.Installed {
		t.Fatalf("expected a valid plan requiring installation: %v", err)
	}
	stopped := errors.New("fixture stops after database initialization")
	result, err := ExecuteNativeLNMPProvision(ctx, profile, operation, plan, func(context.Context) error {
		if _, err := os.Lstat(site.db.site.MySQLData); err == nil {
			return stopped
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	})
	if !errors.Is(err, stopped) || result.Phase != "bundle" || result.Database == nil {
		t.Fatalf("expected interruption before bundle publication: %+v, %v", result, err)
	}
	if _, err := os.Lstat(site.config.Bundle); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("interrupted provisioning unexpectedly published the bundle: %v", err)
	}
	if err := ObserveNativeLNMPPackagePlan(ctx, site.config.Packages, plan.Packages); err != nil {
		t.Fatalf("approved packages did not finish: %v", err)
	}
	observed, err := ObserveNativeLNMPProvision(ctx, profile, operation, plan)
	if err == nil || observed.Phase != "bundle" || observed.Database == nil || *observed.Database != *result.Database {
		t.Fatalf("could not verify the interrupted provisioning: %+v, %v", observed, err)
	}
	if _, err := ExecuteNativeLNMPProvision(ctx, profile, "different-operation", plan, func(context.Context) error { return nil }); err == nil {
		t.Fatal("adopted the database created under a different operation")
	}
	resumed, err := ExecuteNativeLNMPProvision(ctx, profile, operation, plan, func(context.Context) error { return nil })
	if resumed.Database == nil || *resumed.Database != *result.Database {
		t.Fatalf("resume did not reuse the original data directory: %+v, %v", resumed, err)
	}
	if _, err := site.release.Candidate.load(ctx); err != nil {
		t.Fatalf("resume did not publish the approved release bundle: %v", err)
	}
	if os.Getenv("PLUMEGO_LNMP_PROVISION_TEST_ACTIVE") == "1" {
		if err != nil || resumed.Phase != "active" || resumed.Release == nil {
			t.Fatalf("expected an active site: %+v, %v", resumed, err)
		}
		confirmed, err := ObserveNativeLNMPProvision(ctx, profile, operation, plan)
		if err != nil || confirmed.Phase != "active" || confirmed.Release == nil || !confirmed.Release.ObservationOnly ||
			confirmed.Release.ArtifactSHA256 != plan.ReleaseArtifactSHA {
			t.Fatalf("active release was not independently observed: %+v, %v", confirmed, err)
		}
		return
	}
	if err == nil || resumed.Phase != "release" || resumed.Release != nil {
		t.Fatalf("expected release to fail closed in a fixture without systemd: %+v, %v", resumed, err)
	}
}
