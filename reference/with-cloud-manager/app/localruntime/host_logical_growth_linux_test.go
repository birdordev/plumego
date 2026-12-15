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

func TestLiveHostLogicalGrowth(t *testing.T) {
	device, uuid := os.Getenv("CMP_LVM_LV_BLOCK"), os.Getenv("CMP_LVM_FS_UUID")
	target, physical, tool := os.Getenv("CMP_LVM_TARGET"), os.Getenv("CMP_LVM_PV"), os.Getenv("CMP_LVM_TOOL")
	if device == "" || uuid == "" || target == "" || physical == "" || tool == "" {
		t.Skip("requires a disposable LVM group and ext4 data volume")
	}
	card, err := linuxHardwareIdentity()
	if err != nil {
		t.Fatal(err)
	}
	const alias = "fixture-volume"
	logical := &managedLogicalGrowth{Group: os.Getenv("CMP_LVM_VG"), GroupUUID: os.Getenv("CMP_LVM_VG_UUID"),
		Volume: "volume", VolumeUUID: os.Getenv("CMP_LVM_LV_UUID"), PhysicalDevices: []string{physical},
		TargetBytes: 64 << 20, Executable: tool}
	physicalUUID, image := os.Getenv("CMP_LVM_PV_UUID"), os.Getenv("CMP_LVM_PV_IMAGE")
	if physicalUUID != "" {
		logical.PhysicalGrowth = &managedPhysicalGrowth{Device: physical, UUID: physicalUUID}
	}
	cfg := collectorConfig{LinuxHost: &linuxHostSource{Name: "fixture-site", SystemUUID: card,
		Filesystems:   []linuxMount{{Name: alias, Path: target}},
		ManagedMounts: []managedHostMount{{Name: alias, Device: device, UUID: uuid, ManageGrowth: true, LogicalGrowth: logical}}}}
	if !cfg.LinuxHost.valid() {
		t.Fatal("invalid LVM configuration")
	}
	plan := func(action string) OperationPlan {
		t.Helper()
		host, err := readLinuxHost(t.Context(), *cfg.LinuxHost)
		if err != nil || !host.valid() || host.Host == nil || host.Host.Storage == nil {
			t.Fatalf("invalid host snapshot: %v", err)
		}
		mount := host.Host.Storage.Mounts[alias]
		p := mount.GrowthPlan
		if action == "mount" {
			p = mount.Plan
		}
		if p == nil || p.Action != action {
			t.Fatalf("missing %s plan: %+v", action, mount)
		}
		return *p
	}
	gate := func(context.Context) error { return nil }
	run := func(p OperationPlan, execute bool, gate operationGate, wantState string, wantSent bool, wantErr error) {
		t.Helper()
		now := time.Now()
		op := Operation{OperationInput: OperationInput{ID: "fixture", Plan: p}, WriteAuthorizedAt: &now}
		state, sent, err := runHostMountOperation(t.Context(), cfg, op, execute, gate)
		if state != wantState || sent != wantSent || !errors.Is(err, wantErr) {
			t.Fatalf("%s: got %q %t %v, want %q %t %v", p.Action, state, sent, err, wantState, wantSent, wantErr)
		}
	}
	run(plan("mount"), true, gate, volumeMounted, true, nil)
	t.Cleanup(func() {
		if err := syscall.Unmount(target, 0); err != nil {
			t.Error(err)
		}
	})
	checkData := holdOnlinePartitionData(t, target, "logical volume data")
	if logical.PhysicalGrowth != nil {
		resize := func(ctx context.Context, bytes int64) error {
			if err := os.Truncate(image, bytes); err != nil {
				return err
			}
			output, err := exec.CommandContext(ctx, "losetup", "--set-capacity", physical).CombinedOutput()
			if err != nil {
				t.Logf("physical device resize: %s", output)
			}
			return err
		}
		if err := resize(t.Context(), 96<<20); err != nil {
			t.Fatal(err)
		}
		stale := plan(growPhysicalVolume)
		run(stale, true, func(ctx context.Context) error { return resize(ctx, 128<<20) }, "", false, ErrConflict)
		pv := plan(growPhysicalVolume)
		geometry, valid := parseMountGrowth(pv.Manifest)
		if !valid || pv.SHA256 == stale.SHA256 || geometry.BeforeBytes != 60<<20 || geometry.TargetBytes != 124<<20 {
			t.Fatalf("wrong physical growth plan after capacity drift: %+v", geometry)
		}
		run(pv, true, gate, physicalVolumeGrown, true, nil)
		run(pv, false, nil, physicalVolumeGrown, false, nil)
		run(pv, true, gate, "", false, ErrConflict)
	}
	stale := plan(growLogicalVolume)
	run(stale, true, func(context.Context) error { return ErrConflict }, "", false, ErrConflict)
	run(stale, true, func(ctx context.Context) error {
		cmd := exec.CommandContext(ctx, tool, "lvcreate", "--devices", physical, "--nohints", "-L", "8m", "-n", "neighbor", logical.Group)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Logf("concurrent VG metadata change: %s", output)
			return err
		}
		return nil
	}, "", false, ErrConflict)
	current := plan(growLogicalVolume)
	if current.SHA256 == stale.SHA256 {
		t.Fatal("new VG revision retained expired plan")
	}
	growth, valid := parseMountGrowth(current.Manifest)
	if !valid || growth.BeforeBytes != 32<<20 || growth.TargetBytes != 64<<20 {
		t.Fatalf("unexpected LVM capacity plan: %+v", growth)
	}
	run(current, true, gate, logicalVolumeGrown, true, nil)
	run(current, false, nil, logicalVolumeGrown, false, nil)
	run(current, true, gate, "", false, ErrConflict)
	run(plan(growMount), true, gate, volumeGrown, true, nil)
	checkData()
}
