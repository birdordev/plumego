package apitest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
)

func managedLocalVMFixture(t *testing.T, token string) (string, string, localruntime.OperationPlan) {
	t.Helper()
	dir := t.TempDir()
	home, journal := filepath.Join(dir, "vms"), filepath.Join(dir, "journal")
	vm := filepath.Join(home, "fixture")
	for _, name := range []string{vm, journal} {
		if err := os.MkdirAll(name, 0700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"token": token, "vms/fixture/colima.yaml": "cpu: 2\n", "vms/fixture/state": "Stopped",
		"collector": `#!/bin/sh
set -eu
state="$COLIMA_HOME/fixture/state"
case "$1" in
list) printf '{"name":"fixture","status":"%s","cpus":2}\n' "$(cat "$state")";;
start) test "$2" = "fixture"; test "$3" = "--activate=false"
printf 'start\n' >> "$state.calls"
printf 'Running' > "$state";;
*) exit 1;;
esac
`,
	}
	for name, value := range files {
		mode := os.FileMode(0600)
		if name == "collector" {
			mode = 0700
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), mode); err != nil {
			t.Fatal(err)
		}
	}
	config, err := json.Marshal(map[string]any{
		"token_file": filepath.Join(dir, "token"), "operation_journal": journal,
		"colima": map[string]any{"binary": filepath.Join(dir, "collector"), "managed_home": home, "names": []string{"fixture"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(dir, "profile.json")
	if err := os.WriteFile(profile, config, 0600); err != nil {
		t.Fatal(err)
	}
	var result bytes.Buffer
	if err := localruntime.RunVM(t.Context(), []string{"plan", profile, "colima-profile", "fixture", "start"}, &result); err != nil {
		t.Fatal(err)
	}
	var plan localruntime.OperationPlan
	if err := json.Unmarshal(result.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	return profile, filepath.Join(vm, "state.calls"), plan
}

func runManagedLocalAgent(t *testing.T, server *httptest.Server, profile string, read func() localruntime.Operation) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- localruntime.Run(ctx, []string{"watch", "tenant", "project", "mac", profile},
			server.URL, "", nil, io.Discard, server.Client().Transport)
	}()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			t.Fatalf("managed local connector exited before the receipt: %v", err)
		case <-tick.C:
			op := read()
			if op.Status == "rejected" || op.Status == "uncertain" {
				t.Fatalf("unexpected receipt: %+v", op.Receipt)
			}
			if op.Status == "succeeded" {
				cancel()
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatalf("managed local connector did not stop cleanly: %v", err)
				}
				return
			}
		}
	}
}
