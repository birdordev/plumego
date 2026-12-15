//go:build linux

package delivery

import (
	"context"
	"crypto/rand"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestLiveNativeLNMPDirectApprovalChangesAfterSystemdRestart(t *testing.T) {
	if os.Getenv("CMP_TEST_NATIVE_LNMP_RUNTIME_FENCE") != "1" {
		t.Skip("requires a root Linux fixture with systemd")
	}
	if os.Geteuid() != 0 {
		t.Fatal("the isolated systemd fixture requires root")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	name := "plumego-lnmp-fence-" + strings.ToLower(rand.Text()) + ".service"
	cmd := exec.CommandContext(ctx, "/usr/bin/systemd-run", "--quiet", "--collect", "--unit="+name,
		"--property=Type=exec", "/usr/bin/sleep", "60")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("start transient fixture unit: %v %s", err, out)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := runLNMPSystemctl(ctx, "stop", name); err != nil {
			t.Error(err)
		}
	})
	host, err := ServiceHostIdentity()
	if err != nil {
		t.Fatal(err)
	}
	bundle := []byte(`{"candidate":"fixture-v2"}`)
	fingerprint := func() (string, string) {
		t.Helper()
		fields, err := lnmpUnitRuntimeFields(ctx, name)
		invocation := fields["InvocationID"]
		if err != nil || fields["ActiveState"] != "active" || !machineIDPattern.MatchString(invocation) {
			t.Fatalf("transient unit did not report its active invocation: %v", err)
		}
		baseline, err := nativeLNMPBootBaseline(invocation)
		if err != nil {
			t.Fatal(err)
		}
		return invocation, nativeLNMPDirectFingerprint(bundle, host, baseline)
	}
	firstRun, approved := fingerprint()
	if _, again := fingerprint(); again != approved {
		t.Fatal("an unchanged service did not reproduce the direct release fingerprint")
	}
	if err := runLNMPSystemctl(ctx, "restart", name); err != nil {
		t.Fatal(err)
	}
	newRun, fresh := fingerprint()
	if firstRun == newRun || approved == fresh {
		t.Fatal("a real service restart did not invalidate the direct release fingerprint")
	}
}
