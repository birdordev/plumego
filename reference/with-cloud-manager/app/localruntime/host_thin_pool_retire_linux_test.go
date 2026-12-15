package localruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLiveHostThinPoolRetirement(t *testing.T) {
	tool, name, device := os.Getenv("CMP_RETIRE_POOL_TOOL"), os.Getenv("CMP_RETIRE_POOL_VG"), os.Getenv("CMP_RETIRE_POOL_DEVICE")
	if tool == "" || name == "" || device == "" {
		t.Skip("requires a disposable volume group and thin pool")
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
	const alias = "pool"
	poolPath := name + "/" + alias
	poolUUID := lvm("lvs", "--noheadings", "-o", "lv_uuid", poolPath)
	cfg := collectorConfig{LinuxHost: &linuxHostSource{Name: "fixture-site", SystemUUID: card,
		ManagedVolumeGroups: []managedVolumeGroup{{Name: name, Desired: "present", UUID: lvm("vgs", "--noheadings", "-o", "vg_uuid", name),
			ExtentBytes: 4 * MiB, Executable: tool, Devices: []volumeGroupDevice{{Path: device, UUID: lvm("pvs", "--noheadings", "-o", "pv_uuid", device)}},
			ThinPools: []managedThinPool{{Name: alias, UUID: poolUUID, Retire: true, DataBytes: 128 * MiB, MetadataBytes: 8 * MiB}},
		}},
	}}
	if !cfg.LinuxHost.valid() {
		t.Fatal("invalid fixture")
	}
	vg := &cfg.LinuxHost.ManagedVolumeGroups[0]
	native := managedLogicalGrowth{PhysicalDevices: []string{device}, Executable: tool}
	poolPlan := func(want string, plan bool) HostThinPool {
		t.Helper()
		host, err := readLinuxHost(t.Context(), *cfg.LinuxHost)
		if err != nil || !host.valid() || host.Host == nil || host.Host.Storage == nil {
			t.Fatalf("invalid host snapshot: %v", err)
		}
		entry := host.Host.Storage.VolumeGroups[name].ThinPools[alias]
		if entry.State != want || (entry.Plan != nil) != plan {
			t.Fatalf("want pool %s / %t, got %+v", want, plan, entry)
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
	lvm("lvcreate", "--type", "thin-pool", "--name", "other-pool", "-L", "64m", "--poolmetadatasize", "8m", name)
	lvm("lvcreate", "--type", "thin", "--thinpool", name+"/other-pool", "--name", "retained", "-V", "16m")
	pvUUID := vg.Devices[0].UUID
	retained, err := os.OpenFile(filepath.Join("/dev", name, "retained"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := retained.Close(); err != nil {
			t.Error(err)
		}
	}()
	const marker = "unrelated thin volume must survive retirement"
	if _, err := retained.WriteAt([]byte(marker), 4096); err != nil {
		t.Fatal(err)
	}
	if err := retained.Sync(); err != nil {
		t.Fatal(err)
	}
	poolPlan("retire-blocked", false)
	lvm("lvchange", "-an", poolPath)
	vg.ThinPools[0].UUID = vg.UUID
	poolPlan("unavailable", false)
	vg.ThinPools[0].UUID = poolUUID
	plan := *poolPlan("ready", true).Plan
	run(plan, true, func(context.Context) error { return ErrConflict }, "", false, ErrConflict)
	run(plan, false, nil, "", false, nil)
	sequence := lvm("vgs", "--noheadings", "-o", "vg_seqno", name)
	addDependency := func(context.Context) error {
		lvm("lvcreate", "--type", "thin", "--thinpool", poolPath, "--name", "still-in-use", "-V", "16m", "-an")
		lvm("lvchange", "-an", poolPath)
		return nil
	}
	run(plan, true, addDependency, "", false, ErrConflict)
	poolPlan("retire-blocked", false)
	sent, err := removeInactiveThinPool(t.Context(), native, vg.UUID, sequence, poolUUID)
	if !sent || err != nil {
		t.Fatalf("stale native selector failed unexpectedly: %t %v", sent, err)
	}
	if child := lvm("lvs", "--noheadings", "-o", "lv_name", name+"/still-in-use"); child != "still-in-use" {
		t.Fatalf("stale native selector affected member %q", child)
	}
	lvm("lvremove", "-f", name+"/still-in-use")
	lvm("lvchange", "-an", poolPath)
	plan = *poolPlan("ready", true).Plan
	freeExtents := func() int64 {
		t.Helper()
		value, err := strconv.ParseInt(lvm("vgs", "--noheadings", "-o", "vg_free_count", name), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := freeExtents()
	allow := func(context.Context) error { return nil }
	run(plan, true, allow, thinPoolRetired, true, nil)
	run(plan, false, nil, thinPoolRetired, false, nil)
	run(plan, true, allow, "", false, ErrConflict)
	poolPlan("retired", false)
	if reclaimed := (freeExtents() - before) * vg.ExtentBytes; reclaimed != 136*MiB {
		t.Fatalf("reclaimed %d bytes, want %d", reclaimed, 136*MiB)
	}
	buf := make([]byte, len(marker))
	if _, err := retained.ReadAt(buf, 4096); err != nil || string(buf) != marker {
		t.Fatalf("unrelated block data changed: %v", err)
	}
	if _, err := retained.WriteAt([]byte(marker), 8192); err != nil {
		t.Fatal(err)
	}
	if err := retained.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := retained.ReadAt(buf, 8192); err != nil || string(buf) != marker {
		t.Fatalf("unrelated volume cannot read new data: %v", err)
	}
	if got := lvm("pvs", "--noheadings", "-o", "pv_uuid", device); got != pvUUID {
		t.Fatalf("underlying physical volume UUID changed: got %q, want %q", got, pvUUID)
	}
	lvm("lvcreate", "--type", "thin-pool", "--name", alias, "-L", "128m", "--poolmetadatasize", "8m", name)
	lvm("lvchange", "-an", poolPath)
	poolPlan("unavailable", false)
	run(plan, false, nil, "", false, ErrConflict)
	run(plan, true, allow, "", false, ErrConflict)
	if replacement := lvm("lvs", "--noheadings", "-o", "lv_uuid", poolPath); replacement == poolUUID || replacement == "" {
		t.Fatalf("could not confirm that the replacement pool survived: %q", replacement)
	}
}
