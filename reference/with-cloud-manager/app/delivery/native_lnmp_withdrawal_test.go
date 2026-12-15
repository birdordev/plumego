package delivery

import (
	"maps"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestWithdrawnLNMPUnitRejectsRuntimeDrift(t *testing.T) {
	absent := map[string]string{"LoadState": "not-found", "ActiveState": "inactive", "SubState": "dead", "NeedDaemonReload": "no"}
	if !withdrawnLNMPUnit(absent) {
		t.Fatal("absent systemd unit was rejected")
	}
	for field, value := range map[string]string{"LoadState": "loaded", "ActiveState": "failed", "SubState": "running",
		"NeedDaemonReload": "yes", "FragmentPath": "/unexpected.service", "DropInPaths": "/override.conf", "Job": "12"} {
		t.Run(field, func(t *testing.T) {
			fields := maps.Clone(absent)
			fields[field] = value
			if withdrawnLNMPUnit(fields) {
				t.Fatalf("accepted drift in %s", field)
			}
		})
	}
}

func TestLiveNativeLNMPWithdrawalEvidence(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getenv("CMP_TEST_NATIVE_LNMP_WITHDRAWAL") != "1" {
		t.Skip("requires Linux with a running systemd")
	}
	units, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := units.Close(); err != nil {
			t.Error(err)
		}
	}()
	r := nativeLNMPRelease{site: NativeLNMPProfile{Version: "v1"}, units: []string{
		"plumego-lnmp-withdrawal-fixture-mysql.service", "plumego-lnmp-withdrawal-fixture-php.service", "plumego-lnmp-withdrawal-fixture-nginx.service",
	}}
	baseline, err := nativeLNMPBootBaseline("")
	if err != nil {
		t.Fatal(err)
	}
	artifact := strings.Repeat("a", 64)
	proof, err := r.withdrawalEvidence(t.Context(), units, artifact, baseline, true)
	if err != nil || proof == nil || !proof.ObservationOnly || !proof.UnitsWithdrawn || proof.RuntimeSHA256 != baseline {
		t.Fatalf("unexpected withdrawal proof: %+v, %v", proof, err)
	}
	if proof, err := r.withdrawalEvidence(t.Context(), units, artifact, strings.Repeat("b", 64), true); err == nil || proof != nil {
		t.Fatal("a changed boot baseline was accepted")
	}
	if err := units.WriteFile(r.units[0], []byte("[Service]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if proof, err := r.withdrawalEvidence(t.Context(), units, artifact, baseline, true); err == nil || proof != nil {
		t.Fatal("a residual unit file was accepted")
	}
}
