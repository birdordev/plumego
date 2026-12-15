package localruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveHostThinSnapshotRetention(t *testing.T) {
	tool, name, device := os.Getenv("CMP_SNAPSHOT_RETENTION_TOOL"), os.Getenv("CMP_SNAPSHOT_RETENTION_VG"), os.Getenv("CMP_SNAPSHOT_RETENTION_DEVICE")
	if tool == "" || name == "" || device == "" {
		t.Skip("requires a disposable thin pool with a read-only snapshot")
	}
	lvm := func(args ...string) string {
		t.Helper()
		args = append([]string{args[0], "--devices", device, "--nohints"}, args[1:]...)
		out, err := exec.CommandContext(t.Context(), tool, args...).Output()
		if err != nil {
			if failure, ok := err.(*exec.ExitError); ok {
				t.Logf("LVM stderr: %s", failure.Stderr)
			}
			t.Fatalf("fixture command %v: %s %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	card, err := linuxHardwareIdentity()
	if err != nil {
		t.Fatal(err)
	}
	const alias = "retained-point"
	const MiB = 1 << 20
	path := name + "/" + alias
	past, future := time.Now().Add(-time.Hour).UTC().Truncate(time.Second), time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	snapshotUUID := lvm("lvs", "--noheadings", "-o", "lv_uuid", path)
	cfg := collectorConfig{LinuxHost: &linuxHostSource{Name: "fixture-site", SystemUUID: card,
		ManagedVolumeGroups: []managedVolumeGroup{{Name: name, Desired: "present", UUID: lvm("vgs", "--noheadings", "-o", "vg_uuid", name),
			ExtentBytes: 4 * MiB, Executable: tool, Devices: []volumeGroupDevice{{Path: device, UUID: lvm("pvs", "--noheadings", "-o", "pv_uuid", device)}},
			SnapshotRetention: []managedSnapshotRetention{{Name: alias, UUID: snapshotUUID, Pool: "pool",
				PoolUUID: lvm("lvs", "--noheadings", "-o", "lv_uuid", name+"/pool"), RetainUntil: future}},
		}},
	}}
	if !cfg.LinuxHost.valid() {
		t.Fatal("invalid fixture")
	}
	vg := &cfg.LinuxHost.ManagedVolumeGroups[0]
	intent := &vg.SnapshotRetention[0]
	retention := func(want string, plan bool) HostSnapshotRetention {
		t.Helper()
		host, err := readLinuxHost(t.Context(), *cfg.LinuxHost)
		if err != nil || !host.valid() || host.Host == nil || host.Host.Storage == nil {
			t.Fatalf("invalid host snapshot: %v", err)
		}
		entry := host.Host.Storage.VolumeGroups[name].SnapshotRetention[alias]
		if entry.State != want || (entry.Plan != nil) != plan || !entry.RetainUntil.Equal(intent.RetainUntil) {
			t.Fatalf("want retention %s / %t / %s, got %+v", want, plan, intent.RetainUntil, entry)
		}
		return entry
	}
	run := func(p OperationPlan, execute bool, gate operationGate, want string, dispatched bool, wantErr error) {
		t.Helper()
		now := time.Now()
		op := Operation{OperationInput: OperationInput{ID: "fixture", Plan: p}, WriteAuthorizedAt: &now}
		state, sent, err := runHostMountOperation(t.Context(), cfg, op, execute, gate)
		if state != want || sent != dispatched || !errors.Is(err, wantErr) {
			t.Fatalf("%s: got %q %t %v, want %q %t %v", p.Action, state, sent, err, want, dispatched, wantErr)
		}
	}
	origin, err := os.OpenFile(filepath.Join("/dev", name, "original"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := origin.Close(); err != nil {
			t.Error(err)
		}
	}()
	const marker = "original data survives snapshot expiry"
	if _, err := origin.WriteAt([]byte(marker), 4096); err != nil {
		t.Fatal(err)
	}
	if err := origin.Sync(); err != nil {
		t.Fatal(err)
	}
	retention("protected", false)
	intent.RetainUntil = past
	lvm("lvchange", "--ignoreactivationskip", "--activate", "y", path)
	retention("blocked", false)
	lvm("lvchange", "-an", path)
	plan := *retention("ready", true).Plan
	intent.RetainUntil = future
	run(plan, true, func(context.Context) error { return nil }, "", false, ErrConflict)
	retention("protected", false)
	intent.RetainUntil = past
	run(plan, true, func(context.Context) error { return ErrConflict }, "", false, ErrConflict)
	run(plan, false, nil, "", false, nil)
	run(plan, true, func(context.Context) error {
		lvm("lvcreate", "--snapshot", "--name", "restored-in-use", "--permission", "rw", "-an", path)
		return nil
	}, "", false, ErrConflict)
	retention("blocked", false)
	lvm("lvremove", "-f", name+"/restored-in-use")
	plan = *retention("ready", true).Plan
	allow := func(context.Context) error { return nil }
	run(plan, true, allow, thinSnapshotRetired, true, nil)
	run(plan, false, nil, thinSnapshotRetired, false, nil)
	run(plan, true, allow, "", false, ErrConflict)
	retention("removed", false)
	read := make([]byte, len(marker))
	if _, err := origin.ReadAt(read, 4096); err != nil || string(read) != marker {
		t.Fatalf("original changed during snapshot expiry: %q %v", read, err)
	}
	lvm("lvcreate", "--snapshot", "--name", alias, "--permission", "r", "--activate", "n", name+"/original")
	retention("unavailable", false)
	run(plan, true, allow, "", false, ErrConflict)
	run(plan, false, nil, "", false, ErrConflict)
}
