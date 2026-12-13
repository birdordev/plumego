package localruntime

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func verifyNativeReclaim(t *testing.T, site delivery.NativeLNMPProfile, point delivery.SiteRecoveryReceipt, repository string,
	approved Operation, hold *time.Time, prepare func() (Operation, error), apply func(Operation),
) Operation {
	t.Helper()
	ctx := t.Context()
	directory := filepath.Dir(site.MySQLData)
	tick := func(want string, wantError bool) {
		t.Helper()
		var reports []delivery.NativeLNMPReclaimResult
		var err error
		if cli := os.Getenv("CMP_TEST_NATIVE_LNMP_RECOVERY_CLI"); cli != "" {
			cmd := exec.CommandContext(ctx, cli, "native-lnmp-reclaim-tick", "-repository", repository)
			cmd.Stderr = os.Stderr
			var raw []byte
			raw, err = cmd.Output()
			if parseErr := json.Unmarshal(raw, &reports); parseErr != nil {
				t.Fatalf("read reclamation receipt: %v", errors.Join(err, parseErr))
			}
		} else {
			reports, err = delivery.RunNativeLNMPReclaimTick(ctx, repository)
		}
		if len(reports) != 1 || reports[0].State != want || reports[0].ApprovalSHA != approved.Plan.SHA256 ||
			(err != nil) != wantError {
			t.Fatalf("reclamation state = %+v, error = %v, want %s, error=%t", reports, err, want, wantError)
		}
	}
	wait := func() {
		t.Helper()
		timer := time.NewTimer(time.Until(*hold) + 100*time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	tick("scheduled", false)
	changed := filepath.Join(site.Content, "after-retirement.txt")
	if err := os.WriteFile(changed, []byte("post-retirement change"), 0600); err != nil {
		t.Fatal(err)
	}
	wait()
	tick("scheduled", true)
	if _, err := delivery.RetireSiteRecoveryPoint(ctx, repository, point.Point.ID, point.SHA256); !errors.Is(err, delivery.ErrRecoveryPointHeld) {
		t.Fatalf("a queued reclamation must retain its recovery point: %v", err)
	}
	if _, err := delivery.CancelNativeLNMPReclaim(ctx, repository, point.Point.ID, approved.Plan.ArtifactSHA256); err == nil {
		t.Fatal("accepted an incorrect cancellation fingerprint")
	}
	revoke, err := delivery.CancelNativeLNMPReclaim(ctx, repository, point.Point.ID, approved.Plan.SHA256)
	if err != nil || revoke.State != "cancelled" {
		t.Fatalf("cancel scheduled reclaim: %+v %v", revoke, err)
	}
	tick("cancelled", false)
	if err := os.Remove(changed); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(filepath.Dir(directory), "reclaim-foreign")
	mount := filepath.Join(site.Content, "foreign")
	for _, dir := range []string{foreign, mount} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	sentinel := filepath.Join(foreign, "preserve")
	if err := os.WriteFile(sentinel, []byte("outside site"), 0600); err != nil {
		t.Fatal(err)
	}
	*hold = time.Now().UTC().Truncate(time.Second).Add(5 * time.Second)
	next, err := prepare()
	if err != nil {
		t.Fatal(err)
	}
	apply(next)
	approved = next
	wait()
	restore := tamperNativeRecoveryPayload(t, filepath.Join(repository, point.Point.NativeLNMP.Configuration.Manifest.ID, "payload"))
	tick("scheduled", true)
	restore()
	if body, err := exec.CommandContext(ctx, "mount", "--bind", foreign, mount).CombinedOutput(); err != nil {
		t.Fatalf("mount isolated fixture: %v %s", err, body)
	}
	unmount := func() (err error) {
		body, err := exec.CommandContext(ctx, "umount", mount).CombinedOutput()
		if err != nil {
			t.Logf("unmount fixture: %s", body)
		}
		return err
	}
	func() {
		defer func() {
			if err := unmount(); err != nil {
				t.Error(err)
			}
		}()
		tick("scheduled", true)
	}()
	detached := filepath.Join(filepath.Dir(directory), ".plumego-lnmp-reclaim-"+approved.Plan.SHA256)
	if err := os.Rename(directory, detached); err != nil {
		t.Fatal(err)
	}
	tick("reclaimed", false)
	tick("reclaimed", false)
	for _, path := range []string{directory, detached} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("site directory was not reclaimed: %v", err)
		}
	}
	for _, suffix := range []string{"nginx", "php", "mysql"} {
		unit := "plumego-lnmp-" + site.Name + "-" + suffix + ".service"
		if state := nativeRetirementSystemctl(t, "show", "--property=LoadState", "--value", unit); state != "not-found" {
			t.Fatalf("reclaimed unit %s is still %s", unit, state)
		}
	}
	if body, err := os.ReadFile(sentinel); err != nil || string(body) != "outside site" {
		t.Fatalf("unrelated filesystem data was affected: %v", err)
	}
	if _, err := delivery.VerifySiteRecoveryPoint(ctx, repository, point.Point.ID, point.SHA256); err != nil {
		t.Fatalf("reclaimed site lost its recovery point: %v", err)
	}
	recovered := filepath.Join(filepath.Dir(repository), "after-reclaim-recovery")
	if _, err := delivery.StageNativeLNMPRecoveryPoint(ctx, repository, point.Point.ID, point.SHA256, recovered); err != nil {
		t.Fatalf("stage recovery point after reclaiming the source: %v", err)
	}
	if body, err := os.ReadFile(filepath.Join(recovered, "website", "index.html")); err != nil || string(body) != "v3" {
		t.Fatalf("restore website from reclaimed source: %q %v", body, err)
	}
	return approved
}
