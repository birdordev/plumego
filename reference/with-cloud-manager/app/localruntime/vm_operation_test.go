package localruntime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagedVMLifecycle(t *testing.T) {
	for _, kind := range []string{"colima-profile", "lima-vm"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			home := filepath.Join(dir, "runtime")
			vmdir := filepath.Join(home, "fixture")
			if err := os.MkdirAll(vmdir, 0700); err != nil {
				t.Fatal(err)
			}
			filename, variable := "colima.yaml", "COLIMA_HOME"
			if kind == "lima-vm" {
				filename, variable = "lima.yaml", "LIMA_HOME"
			}
			path := filepath.Join(vmdir, filename)
			writeVMFixture(t, path, "cpus: 2\n", 0600)
			writeVMFixture(t, filepath.Join(vmdir, "state"), "Stopped", 0600)
			binary := filepath.Join(dir, "native")
			script := `#!/bin/sh
set -eu
test -z "${CLOUD_MANAGER_API_TOKEN-}"
state="$MANAGED_ROOT/fixture/state"
case "$1" in
list) printf '{"name":"fixture","status":"%s","cpus":2}\n' "$(cat "$state")" ;;
start)
  test "$2" = "fixture"
  test "$3" = "$EXPECTED_FLAG"
  printf Running > "$state"
  printf start >> "$state.calls" ;;
stop)
  test "$2" = "fixture"
  printf Stopped > "$state"
  printf stop >> "$state.calls" ;;
*) exit 1 ;;
esac
`
			flag := "--activate=false"
			if kind == "lima-vm" {
				flag = "--tty=false"
			}
			writeVMFixture(t, binary, strings.NewReplacer("MANAGED_ROOT", variable, "$EXPECTED_FLAG", flag).Replace(script), 0700)
			source := &vmSource{Binary: binary, Names: []string{"fixture"}, ManagedHome: home}
			var cfg collectorConfig
			switch kind {
			case "colima-profile":
				cfg.Colima = source
			case "lima-vm":
				cfg.Lima = source
			}
			for _, action := range []string{"start", "stop"} {
				plan, err := planVM(t.Context(), cfg, OperationPlan{Target: "fixture", Kind: kind, Action: action})
				if err != nil || !plan.valid() {
					t.Fatalf("invalid plan %+v: %v", plan, err)
				}
				op := Operation{OperationInput: OperationInput{ID: action, Plan: plan.OperationPlan}}
				state, sent := vmOperation(t.Context(), cfg, op, false, nil)
				if sent || plan.matchesState(state) {
					t.Fatalf("incorrect receipt before executing: %s, %t", state, sent)
				}
				state, sent = vmOperation(t.Context(), cfg, op, true, nil)
				if !sent || !plan.matchesState(state) {
					t.Fatalf("operation did not reach the expected state: %s, %t", state, sent)
				}
				state, sent = vmOperation(t.Context(), cfg, op, false, nil)
				if sent || !plan.matchesState(state) {
					t.Fatalf("receipt reconciliation failed: %s, %t", state, sent)
				}
				writeVMFixture(t, path, "cpus: 4\n", 0600)
				state, sent = vmOperation(t.Context(), cfg, op, true, nil)
				if sent || state != "" {
					t.Fatal("profile drift was not rejected")
				}
				writeVMFixture(t, path, "cpus: 2\n", 0600)
			}
			data, err := os.ReadFile(filepath.Join(vmdir, "state.calls"))
			if err != nil || string(data) != "startstop" {
				t.Fatalf("unintended native write: %q %v", data, err)
			}
		})
	}
}

func writeVMFixture(t *testing.T, path, data string, perm os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), perm); err != nil {
		t.Fatal(err)
	}
}
