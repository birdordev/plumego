package localruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestLiveHostThinPoolCreation(t *testing.T) {
	tool, name, device := os.Getenv("CMP_CREATE_POOL_TOOL"), os.Getenv("CMP_CREATE_POOL_VG"), os.Getenv("CMP_CREATE_POOL_DEVICE")
	if tool == "" || name == "" || device == "" {
		t.Skip("requires a disposable volume group")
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
	const pool = "app-pool"
	cfg := collectorConfig{LinuxHost: &linuxHostSource{Name: "fixture-site", SystemUUID: card,
		ManagedVolumeGroups: []managedVolumeGroup{{Name: name, Desired: "present", UUID: lvm("vgs", "--noheadings", "-o", "vg_uuid", name),
			ExtentBytes: 4 * MiB, Executable: tool, Devices: []volumeGroupDevice{{Path: device, UUID: lvm("pvs", "--noheadings", "-o", "pv_uuid", device)}},
			ThinPools: []managedThinPool{{Name: pool, DataBytes: 128 * MiB, MetadataBytes: 8 * MiB, ChunkBytes: 128 << 10}},
		}},
	}}
	if !cfg.LinuxHost.valid() {
		t.Fatal("invalid fixture")
	}
	vg := &cfg.LinuxHost.ManagedVolumeGroups[0]
	intent := &vg.ThinPools[0]
	snapshot := func() HostVolumeGroup {
		t.Helper()
		host, err := readLinuxHost(t.Context(), *cfg.LinuxHost)
		if err != nil || !host.valid() || host.Host == nil || host.Host.Storage == nil {
			t.Fatalf("invalid host snapshot: %v", err)
		}
		return host.Host.Storage.VolumeGroups[name]
	}
	poolPlan := func(wantState string, plan bool) HostThinPool {
		t.Helper()
		slot := snapshot().ThinPools[pool]
		if slot.State != wantState || (slot.Plan != nil) != plan {
			t.Fatalf("want pool %s / %t, got %+v", wantState, plan, slot)
		}
		return slot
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
	intent.DataBytes = 440 * MiB
	poolPlan("absent", false)
	intent.DataBytes = 128 * MiB
	plan := *poolPlan("absent", true).Plan
	run(plan, true, func(context.Context) error { return ErrConflict }, "", false, ErrConflict)
	run(plan, false, nil, "", false, nil)
	run(plan, true, func(context.Context) error {
		lvm("lvcreate", "-an", "-L", "16m", "--name", "reservation", name)
		return nil
	}, "", false, ErrConflict)
	plan = *poolPlan("absent", true).Plan
	allow := func(context.Context) error { return nil }
	lvm("lvcreate", "--type", "thin-pool", "--name", pool, "-L", "128m", "--poolmetadatasize", "8m", "--chunksize", "128k", name)
	poolPlan("unavailable", false)
	run(plan, false, nil, "", false, nil)
	run(plan, true, allow, "", false, ErrConflict)
	lvm("lvremove", "-f", name+"/"+pool)
	plan = *poolPlan("absent", true).Plan
	run(plan, true, allow, thinPoolCreated, true, nil)
	run(plan, false, nil, thinPoolCreated, false, nil)
	run(plan, true, allow, "", false, ErrConflict)
	created := poolPlan("current", false)
	if created.UUID == "" || created.UUID != lvm("lvs", "--noheadings", "-o", "lv_uuid", name+"/"+pool) ||
		created.DataBytes != 128*MiB || created.MetadataBytes != 8*MiB {
		t.Fatalf("wrong pool readback: %+v", created)
	}
	intent.UUID, intent.ChunkBytes = created.UUID, 0
	vg.ThinVolumes = []managedThinVolume{{Name: "managed-data", Pool: pool, PoolUUID: created.UUID, SizeBytes: 16 * MiB}}
	volume := snapshot().ThinVolumes["managed-data"]
	if volume.Plan == nil {
		t.Fatalf("created pool did not offer thin volume creation: %+v", volume)
	}
	run(*volume.Plan, true, allow, thinVolumeCreated, true, nil)
	intent.DataBytes = 192 * MiB
	run(*poolPlan("ready", true).Plan, true, allow, thinPoolGrown, true, nil)
	poolPlan("current", false)
}
