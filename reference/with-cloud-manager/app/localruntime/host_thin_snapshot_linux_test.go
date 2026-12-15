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

func TestLiveHostThinSnapshotCreation(t *testing.T) {
	tool, name, device := os.Getenv("CMP_THIN_SNAPSHOT_TOOL"), os.Getenv("CMP_THIN_SNAPSHOT_VG"), os.Getenv("CMP_THIN_SNAPSHOT_DEVICE")
	if tool == "" || name == "" || device == "" {
		t.Skip("requires a disposable thin pool with an active thin origin")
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
	const MiB = 1 << 20
	const alias = "point-in-time"
	originUUID := lvm("lvs", "--noheadings", "-o", "lv_uuid", name+"/original")
	cfg := collectorConfig{LinuxHost: &linuxHostSource{Name: "fixture-site", SystemUUID: card,
		ManagedVolumeGroups: []managedVolumeGroup{{Name: name, Desired: "present", UUID: lvm("vgs", "--noheadings", "-o", "vg_uuid", name),
			ExtentBytes: 4 * MiB, Executable: tool, Devices: []volumeGroupDevice{{Path: device, UUID: lvm("pvs", "--noheadings", "-o", "pv_uuid", device)}},
			ThinSnapshots: []managedThinSnapshot{{Name: alias, Origin: "original", OriginUUID: originUUID,
				Pool: "pool", PoolUUID: lvm("lvs", "--noheadings", "-o", "lv_uuid", name+"/pool")}},
		}},
	}}
	if !cfg.LinuxHost.valid() {
		t.Fatal("invalid fixture")
	}
	vg := &cfg.LinuxHost.ManagedVolumeGroups[0]
	snapshotPlan := func(want string, plan bool) HostThinSnapshot {
		t.Helper()
		host, err := readLinuxHost(t.Context(), *cfg.LinuxHost)
		if err != nil || !host.valid() || host.Host == nil || host.Host.Storage == nil {
			t.Fatalf("invalid host snapshot: %v", err)
		}
		entry := host.Host.Storage.VolumeGroups[name].ThinSnapshots[alias]
		if entry.State != want || (entry.Plan != nil) != plan {
			t.Fatalf("want snapshot %s / %t, got %+v", want, plan, entry)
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
	writeOrigin := func(value string) {
		t.Helper()
		if _, err := origin.WriteAt([]byte(value), 4096); err != nil {
			t.Fatal(err)
		}
		if err := origin.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	writeOrigin("version=0001")
	vg.ThinSnapshots[0].OriginUUID = vg.UUID
	snapshotPlan("unavailable", false)
	vg.ThinSnapshots[0].OriginUUID = originUUID
	lvm("lvcreate", "--type", "thin", "--thinpool", name+"/pool", "--name", "booked", "-V", "108m", "-an")
	snapshotPlan("blocked", false)
	lvm("lvremove", "-f", name+"/booked")
	plan := *snapshotPlan("ready", true).Plan
	run(plan, true, func(context.Context) error { return ErrConflict }, "", false, ErrConflict)
	run(plan, false, nil, "", false, nil)
	run(plan, true, func(context.Context) error {
		lvm("lvextend", "-L", "20m", name+"/original")
		return nil
	}, "", false, ErrConflict)
	plan = *snapshotPlan("ready", true).Plan
	allow := func(context.Context) error { return nil }
	lvm("lvcreate", "--snapshot", "--name", alias, "--permission", "r", "--activate", "n", name+"/original")
	snapshotPlan("present", false)
	run(plan, false, nil, "", false, nil)
	run(plan, true, allow, "", false, ErrConflict)
	lvm("lvremove", "-f", name+"/"+alias)
	plan = *snapshotPlan("ready", true).Plan
	run(plan, true, allow, thinSnapshotCreated, true, nil)
	run(plan, false, nil, thinSnapshotCreated, false, nil)
	run(plan, true, allow, "", false, ErrConflict)
	writeOrigin("version=0002")
	lvm("lvchange", "--ignoreactivationskip", "--activate", "y", name+"/"+alias)
	copy, err := os.Open(filepath.Join("/dev", name, alias))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := copy.Close(); err != nil {
			t.Error(err)
		}
	}()
	read := make([]byte, len("version=0001"))
	if _, err := copy.ReadAt(read, 4096); err != nil || string(read) != "version=0001" {
		t.Fatalf("snapshot point in time did not survive source write: %q %v", read, err)
	}
	if _, err := origin.ReadAt(read, 4096); err != nil || string(read) != "version=0002" {
		t.Fatalf("unexpected source data: %q %v", read, err)
	}
	snapshotPlan("present", false)
}
