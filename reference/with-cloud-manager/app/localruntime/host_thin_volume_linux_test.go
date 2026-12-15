package localruntime

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveHostThinVolumeCreation(t *testing.T) {
	tool, name, device := os.Getenv("CMP_THIN_TOOL"), os.Getenv("CMP_THIN_VG"), os.Getenv("CMP_THIN_DEVICE")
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
	const alias = "new-data"
	poolID := lvm("lvs", "--noheadings", "-o", "lv_uuid", name+"/pool")
	intent := managedThinVolume{Name: alias, Pool: "pool", PoolUUID: poolID, SizeBytes: 16 << 20}
	cfg := collectorConfig{LinuxHost: &linuxHostSource{Name: "fixture-site", SystemUUID: card,
		ManagedVolumeGroups: []managedVolumeGroup{{Name: name, Desired: "present", UUID: lvm("vgs", "--noheadings", "-o", "vg_uuid", name),
			ExtentBytes: 4 << 20, Executable: tool, Devices: []volumeGroupDevice{{Path: device, UUID: lvm("pvs", "--noheadings", "-o", "pv_uuid", device)}},
			ThinVolumes: []managedThinVolume{intent},
		}},
	}}
	if !cfg.LinuxHost.valid() {
		t.Fatal("invalid fixture")
	}
	profile := &cfg.LinuxHost.ManagedVolumeGroups[0].ThinVolumes[0]
	snapshot := func(want string) *OperationPlan {
		t.Helper()
		host, err := readLinuxHost(t.Context(), *cfg.LinuxHost)
		if err != nil || !host.valid() || host.Host == nil || host.Host.Storage == nil {
			t.Fatalf("invalid host snapshot: %v", err)
		}
		entry := host.Host.Storage.VolumeGroups[name].ThinVolumes[alias]
		if entry.State != want || (entry.Plan != nil) != (want == "ready") {
			t.Fatalf("want %q, got %+v", want, entry)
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
	profile.PoolUUID = lvm("vgs", "--noheadings", "-o", "vg_uuid", name)
	snapshot("unavailable")
	profile.PoolUUID = poolID
	lvm("lvcreate", "--type", "thin", "--thinpool", name+"/pool", "--name", "reservation", "-V", "184m", "-an")
	snapshot("blocked")
	lvm("lvremove", "-f", name+"/reservation")
	plan := *snapshot("ready")
	run(plan, true, func(context.Context) error { return ErrConflict }, "", false, ErrConflict)
	run(plan, false, nil, "", false, nil)
	run(plan, true, func(context.Context) error {
		lvm("lvchange", "--zero", "n", name+"/pool")
		return nil
	}, "", false, ErrConflict)
	snapshot("blocked")
	lvm("lvchange", "--zero", "y", name+"/pool")
	plan = *snapshot("ready")
	allow := func(context.Context) error { return nil }
	lvm("lvcreate", "--type", "thin", "--thinpool", name+"/pool", "--name", alias, "-V", "16m", "-an", "--setactivationskip", "y")
	snapshot("present")
	run(plan, false, nil, "", false, nil)
	run(plan, true, allow, "", false, ErrConflict)
	lvm("lvremove", "-f", name+"/"+alias)
	plan = *snapshot("ready")
	run(plan, true, allow, thinVolumeCreated, true, nil)
	run(plan, false, nil, thinVolumeCreated, false, nil)
	run(plan, true, allow, "", false, ErrConflict)
	snapshot("present")
	lvm("lvchange", "--ignoreactivationskip", "--activate", "y", name+"/"+alias)
	volume, err := os.Open(filepath.Join("/dev", name, alias))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := volume.Close(); err != nil {
			t.Error(err)
		}
	}()
	data := make([]byte, 4096)
	zeros := make([]byte, len(data))
	for _, offset := range []int64{0, intent.SizeBytes / 2, intent.SizeBytes - int64(len(data))} {
		if n, err := volume.ReadAt(data, offset); err != nil || n != len(data) || !bytes.Equal(data, zeros) {
			t.Fatalf("verify initial block at %d: read %d bytes, err %v", offset, n, err)
		}
	}
}
