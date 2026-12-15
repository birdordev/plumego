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

func TestLiveHostThinPoolGrowth(t *testing.T) {
	tool, name, device := os.Getenv("CMP_POOL_TOOL"), os.Getenv("CMP_POOL_VG"), os.Getenv("CMP_POOL_DEVICE")
	if tool == "" || name == "" || device == "" {
		t.Skip("requires a disposable active thin pool")
	}
	lvm := func(args ...string) string {
		t.Helper()
		args = append([]string{args[0], "--devices", device, "--nohints"}, args[1:]...)
		out, err := exec.CommandContext(t.Context(), tool, args...).Output()
		if err != nil {
			if failure, ok := err.(*exec.ExitError); ok {
				t.Logf("LVM stderr: %s", failure.Stderr)
			}
			t.Fatalf("fixture LVM command %v: %s %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	card, err := linuxHardwareIdentity()
	if err != nil {
		t.Fatal(err)
	}
	const alias = "pool"
	const MiB = 1 << 20
	poolUUID := lvm("lvs", "--noheadings", "-o", "lv_uuid", name+"/"+alias)
	cfg := collectorConfig{LinuxHost: &linuxHostSource{Name: "fixture-site", SystemUUID: card,
		ManagedVolumeGroups: []managedVolumeGroup{{Name: name, Desired: "present", UUID: lvm("vgs", "--noheadings", "-o", "vg_uuid", name),
			ExtentBytes: 4 * MiB, Executable: tool, Devices: []volumeGroupDevice{{Path: device, UUID: lvm("pvs", "--noheadings", "-o", "pv_uuid", device)}},
			ThinPools: []managedThinPool{{Name: alias, UUID: poolUUID, DataBytes: 192 * MiB, MetadataBytes: 16 * MiB}},
		}},
	}}
	if !cfg.LinuxHost.valid() {
		t.Fatal("invalid fixture")
	}
	profile := &cfg.LinuxHost.ManagedVolumeGroups[0].ThinPools[0]
	snapshot := func(want string, data, meta int64) *OperationPlan {
		t.Helper()
		host, err := readLinuxHost(t.Context(), *cfg.LinuxHost)
		if err != nil || !host.valid() || host.Host == nil || host.Host.Storage == nil {
			t.Fatalf("invalid host snapshot: %v", err)
		}
		entry := host.Host.Storage.VolumeGroups[name].ThinPools[alias]
		if entry.State != want || entry.DataBytes != data || entry.MetadataBytes != meta || (entry.Plan != nil) != (want == "ready") {
			t.Fatalf("want %q %d %d; got %+v", want, data, meta, entry)
		}
		return entry.Plan
	}
	run := func(p OperationPlan, execute bool, gate operationGate, want string, dispatched bool, wantErr error) {
		t.Helper()
		now := time.Now()
		op := Operation{OperationInput: OperationInput{ID: "fixture", Plan: p}, WriteAuthorizedAt: &now}
		state, sent, err := runHostMountOperation(t.Context(), cfg, op, execute, gate)
		if state != want || sent != dispatched || !errors.Is(err, wantErr) {
			t.Fatalf("got %q %t %v, want %q %t %v", state, sent, err, want, dispatched, wantErr)
		}
	}
	lvm("lvcreate", "--type", "thin", "--thinpool", name+"/pool", "--name", "live-data", "-V", "16m")
	active, err := os.OpenFile(filepath.Join("/dev", name, "live-data"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := active.Close(); err != nil {
			t.Error(err)
		}
	}()
	const marker = "data survived the thin pool extension"
	if _, err := active.WriteAt([]byte(marker), 4096); err != nil {
		t.Fatal(err)
	}
	if err := active.Sync(); err != nil {
		t.Fatal(err)
	}
	checkData := func() {
		t.Helper()
		buf := make([]byte, len(marker))
		if _, err := active.ReadAt(buf, 4096); err != nil || string(buf) != marker {
			t.Fatalf("live block data changed: %v", err)
		}
	}
	profile.UUID = cfg.LinuxHost.ManagedVolumeGroups[0].UUID
	snapshot("unavailable", 0, 0)
	profile.UUID = poolUUID
	profile.DataBytes = 512 * MiB
	snapshot("blocked", 128*MiB, 8*MiB)
	profile.DataBytes = 192 * MiB
	plan := *snapshot("ready", 128*MiB, 8*MiB)
	run(plan, true, func(context.Context) error { return ErrConflict }, "", false, ErrConflict)
	run(plan, false, nil, "", false, nil)
	run(plan, true, func(context.Context) error {
		lvm("lvcreate", "-an", "-L", "16m", "--name", "reserve", name)
		return nil
	}, "", false, ErrConflict)
	plan = *snapshot("ready", 128*MiB, 8*MiB)
	allow := func(context.Context) error { return nil }
	run(plan, true, allow, thinPoolGrown, true, nil)
	run(plan, false, nil, thinPoolGrown, false, nil)
	run(plan, true, allow, "", false, ErrConflict)
	snapshot("current", 192*MiB, 16*MiB)
	checkData()
	profile.MetadataBytes = 24 * MiB
	plan = *snapshot("ready", 192*MiB, 16*MiB)
	run(plan, true, allow, thinPoolGrown, true, nil)
	snapshot("current", 192*MiB, 24*MiB)
	checkData()
	profile.DataBytes = 224 * MiB
	plan = *snapshot("ready", 192*MiB, 24*MiB)
	run(plan, true, allow, thinPoolGrown, true, nil)
	snapshot("current", 224*MiB, 24*MiB)
	checkData()
}
