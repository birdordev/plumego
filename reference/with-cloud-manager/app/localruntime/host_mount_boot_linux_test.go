package localruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestHostBootMountTableConflicts(t *testing.T) {
	profile := managedHostMount{Name: "volume", UUID: "12345678-abcd-4321-8000-000000000001",
		path: "/mnt/data", Device: "/dev/test", ReadOnly: true, ManageBoot: true}
	entry, offset, err := inspectMountTable(nil, profile, "7:3")
	if err != nil || offset != -1 || !strings.Contains(entry, "ro,noload,nosuid,nodev,noexec,nofail") {
		t.Fatalf("invalid read-only entry: %q %d %v", entry, offset, err)
	}
	const prefix = "# admin's comment\n"
	if _, offset, err := inspectMountTable([]byte(prefix+entry), profile, "7:3"); err != nil || offset != len(prefix) {
		t.Fatalf("managed entry was not recognized: %d %v", offset, err)
	}
	for _, line := range []string{
		entry + entry,
		strings.Replace(entry, "ro,noload", "rw", 1),
		"/dev/test /mnt/other ext4 defaults 0 0\n",
		"UUID=" + strings.ToUpper(profile.UUID) + " /mnt/other ext4 defaults 0 0\n",
		"/dev/other /mnt/data ext4 defaults 0 0\n",
		"/dev/other /mnt/data/nested ext4 defaults 0 0\n",
		"/dev/other /mnt/unrelated ext4 defaults 0 0 # plumego:volume\n",
		"/dev/other /mnt/unrelated\n",
		"# missing newline",
	} {
		if _, _, err := inspectMountTable([]byte(line), profile, "7:3"); !errors.Is(err, ErrConflict) {
			t.Errorf("conflicting table was accepted: %q: %v", line, err)
		}
	}
}

func TestLiveHostBootVolumeMount(t *testing.T) {
	path := os.Getenv("CMP_TEST_HOST_MOUNT_PATH")
	profile := managedHostMount{Name: "fixture-volume", path: path, ManageBoot: true,
		Device: os.Getenv("CMP_TEST_HOST_MOUNT_DEVICE"), UUID: os.Getenv("CMP_TEST_HOST_MOUNT_UUID")}
	if path == "" || profile.Device == "" || profile.UUID == "" {
		t.Skip("requires a disposable ext4 loop device in a private mount namespace")
	}
	card, err := linuxHardwareIdentity()
	if err != nil {
		t.Fatal(err)
	}
	table := filepath.Join(t.TempDir(), "fstab")
	const original = "# fixture mount table\n# preserve bytes and permissions\n"
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(table, []byte(body), 0640); err != nil {
			t.Fatal(err)
		}
	}
	write(original)
	planFor := func(action string) OperationPlan {
		t.Helper()
		plan, err := inspectHostMountBootPlan(table, profile, card, mountGeneration())
		if err != nil || !plan.valid() || plan.Action != action {
			t.Fatalf("plan for %s: %+v %v", action, plan, err)
		}
		return plan
	}
	run := func(plan OperationPlan, execute bool, gate operationGate, wantState string, wantSent bool, wantErr error) {
		t.Helper()
		state, sent, err := runHostMountBootOperation(t.Context(), table, profile, plan, execute, gate)
		if state != wantState || sent != wantSent || !errors.Is(err, wantErr) {
			t.Fatalf("%s: got %q %t %v, want %q %t %v", plan.Action, state, sent, err, wantState, wantSent, wantErr)
		}
	}
	plan := planFor(enableMountBoot)
	run(plan, true, func(context.Context) error { return ErrConflict }, "", false, ErrConflict)
	run(plan, true, func(context.Context) error {
		write(original + "# edited by administrator during approval\n")
		return nil
	}, "", false, ErrConflict)
	run(plan, false, nil, "", false, nil)
	gate := func(context.Context) error { return nil }
	write(original)
	run(planFor(enableMountBoot), true, gate, mountBootEnabled, true, nil)
	run(plan, false, nil, mountBootEnabled, false, nil)
	if out, err := exec.CommandContext(t.Context(), "findmnt", "--verify", "--tab-file", table).CombinedOutput(); err != nil {
		t.Fatalf("findmnt rejected boot configuration: %s %v", out, err)
	}
	if out, err := exec.CommandContext(t.Context(), "mount", "-T", table, path).CombinedOutput(); err != nil {
		t.Fatalf("cannot mount from generated fstab: %s %v", out, err)
	}
	defer func() {
		if err := syscall.Unmount(path, 0); err != nil {
			t.Error(err)
		}
	}()
	data := filepath.Join(path, "boot-fixture-data")
	if err := os.WriteFile(data, []byte("durable mount"), 0600); err != nil {
		t.Fatal(err)
	}
	plan = planFor(disableMountBoot)
	run(plan, true, gate, mountBootDisabled, true, nil)
	run(plan, false, nil, mountBootDisabled, false, nil)
	body, err := os.ReadFile(table)
	if err != nil || string(body) != original {
		t.Fatalf("operator contents changed: %q %v", body, err)
	}
	info, err := os.Stat(table)
	if err != nil || info.Mode().Perm() != 0640 {
		t.Fatalf("operator mode changed: %v %v", info, err)
	}
	payload, err := os.ReadFile(data)
	if err != nil || string(payload) != "durable mount" {
		t.Fatalf("disabling boot option affected live mount: %q %v", payload, err)
	}
}
