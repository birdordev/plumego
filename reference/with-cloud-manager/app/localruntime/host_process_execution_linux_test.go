package localruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestLiveHostProcessTermination(t *testing.T) {
	if os.Getenv("CMP_LIVE_PROCESS_TERMINATION") != "1" {
		t.Skip("requires an isolated Linux host and a non-root fixture process")
	}
	card, err := linuxHardwareIdentity()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command("/usr/bin/sleep", "120")
	child.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	t.Cleanup(func() {
		if waited {
			return
		}
		if err := child.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Error(err)
		}
		var exited *exec.ExitError
		if err := child.Wait(); err != nil && !errors.As(err, &exited) {
			t.Error(err)
		}
	})
	cfg := collectorConfig{LinuxHost: &linuxHostSource{Name: "fixture", SystemUUID: card, Processes: []string{"sleep"},
		TerminableProcesses: []terminableProcess{{Name: "sleep", Executable: "/usr/bin/sleep", UID: 65534}}}}
	if !cfg.LinuxHost.valid() {
		t.Fatal("invalid process profile")
	}
	host, err := readLinuxHost(t.Context(), *cfg.LinuxHost)
	if err != nil || host.Host == nil || host.Host.Processes == nil || !host.valid() {
		t.Fatalf("could not collect process fixture: %v", err)
	}
	var original *OperationPlan
	for _, item := range host.Host.Processes.Items {
		if item.PID == int64(child.Process.Pid) {
			original = item.Termination
		}
	}
	if original == nil {
		t.Fatal("non-root fixture was not eligible")
	}
	op := Operation{OperationInput: OperationInput{ID: "terminate-sleep", Plan: *original}}
	gateCalls := 0
	gate := func(context.Context) error { gateCalls++; return nil }
	stale := op
	stale.Plan.Size++
	stale.Plan.SHA256 = stale.Plan.processFingerprint()
	if state, sent, err := runHostProcessTermination(t.Context(), cfg, stale, true, gate); state != "" || sent || err == nil || gateCalls != 0 {
		t.Fatalf("reused PID reached authorization: %q %t %v", state, sent, err)
	}
	if state, sent, err := runHostProcessTermination(t.Context(), cfg, op, true, func(context.Context) error {
		return ErrConflict
	}); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("revoked process reached dispatch: %q %t %v", state, sent, err)
	}
	if state, sent, err := runHostProcessTermination(t.Context(), cfg, op, true, gate); state != processTerminated || !sent || err != nil || gateCalls != 1 {
		t.Fatalf("termination not verified: %q %t %v", state, sent, err)
	}
	err = child.Wait()
	waited = true
	var result *exec.ExitError
	if !errors.As(err, &result) || result.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
		t.Fatalf("fixture did not receive SIGTERM: %v", err)
	}
	now := time.Now()
	op.WriteAuthorizedAt = &now
	if state, sent, err := runHostProcessTermination(t.Context(), cfg, op, false, nil); state != processTerminated || sent || err != nil {
		t.Fatalf("read-only reconciliation failed: %q %t %v", state, sent, err)
	}
}
