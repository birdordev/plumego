package localruntime

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestExt4GrowthGeometry(t *testing.T) {
	body := make([]byte, 0x154)
	binary.LittleEndian.PutUint16(body[0x38:], 0xef53)
	binary.LittleEndian.PutUint32(body[0x04:], 8192)
	binary.LittleEndian.PutUint32(body[0x18:], 2)
	binary.LittleEndian.PutUint32(body[0x5c:], 0x4)
	binary.LittleEndian.PutUint32(body[0x60:], 0xc0)
	binary.LittleEndian.PutUint32(body[0x150:], 1)
	before := (int64(1)<<32 + 8192) * 4096
	if got, err := ext4Geometry(body, before+32768); err != nil || got.bytes != before || got.blockBytes != 4096 {
		t.Fatalf("64-bit ext4 geometry: %+v %v", got, err)
	}
	if _, err := ext4Geometry(body, before-4096); !errors.Is(err, ErrConflict) {
		t.Fatalf("block device smaller than ext4 was accepted: %v", err)
	}
	binary.LittleEndian.PutUint32(body[0x64:], 0x200)
	if _, err := ext4Geometry(body, before+32768); !errors.Is(err, ErrConflict) {
		t.Fatalf("bigalloc filesystem was accepted: %v", err)
	}
}

func TestLiveHostVolumeGrowth(t *testing.T) {
	device := os.Getenv("CMP_TEST_HOST_MOUNT_DEVICE")
	uuid := os.Getenv("CMP_TEST_HOST_MOUNT_UUID")
	target := os.Getenv("CMP_TEST_HOST_MOUNT_PATH")
	image := os.Getenv("CMP_TEST_HOST_GROWTH_IMAGE")
	if device == "" || uuid == "" || target == "" || image == "" {
		t.Skip("requires a disposable ext4 loop device in a private mount namespace")
	}
	card, err := linuxHardwareIdentity()
	if err != nil {
		t.Fatal(err)
	}
	const alias = "fixture-volume"
	cfg := collectorConfig{LinuxHost: &linuxHostSource{Name: "fixture-site", SystemUUID: card,
		Filesystems:   []linuxMount{{Name: alias, Path: target}},
		ManagedMounts: []managedHostMount{{Name: alias, Device: device, UUID: uuid, ManageGrowth: true}}}}
	if !cfg.LinuxHost.valid() {
		t.Fatal("fixture host profile is invalid")
	}
	snapshot := func() HostMount {
		t.Helper()
		host, err := readLinuxHost(t.Context(), *cfg.LinuxHost)
		if err != nil || !host.valid() || host.Host == nil || host.Host.Storage == nil {
			t.Fatalf("host snapshot: %v", err)
		}
		return host.Host.Storage.Mounts[alias]
	}
	slot := snapshot()
	if slot.Plan == nil || slot.Plan.Action != "mount" || slot.GrowthPlan != nil || slot.Growth != "unavailable" {
		t.Fatalf("unexpected unmounted storage: %+v", slot)
	}
	gate := func(context.Context) error { return nil }
	run := func(plan OperationPlan, execute bool, gate operationGate, authorized bool, wantState string, wantSent bool, wantErr error) {
		t.Helper()
		op := Operation{OperationInput: OperationInput{ID: "fixture", Plan: plan}}
		if authorized {
			now := time.Now()
			op.WriteAuthorizedAt = &now
		}
		state, sent, err := runHostMountOperation(t.Context(), cfg, op, execute, gate)
		if state != wantState || sent != wantSent || !errors.Is(err, wantErr) {
			t.Fatalf("%s: %q %t %v, expected %q %t %v", plan.Action, state, sent, err, wantState, wantSent, wantErr)
		}
	}
	run(*slot.Plan, true, gate, false, volumeMounted, true, nil)
	defer func() {
		if err := syscall.Unmount(target, 0); err != nil {
			t.Error(err)
		}
	}()
	sample := filepath.Join(target, "saved-data")
	if err := os.WriteFile(sample, []byte("verified before and after growth"), 0600); err != nil {
		t.Fatal(err)
	}
	var initial syscall.Statfs_t
	if err := syscall.Statfs(target, &initial); err != nil {
		t.Fatal(err)
	}
	slot = snapshot()
	if slot.GrowthPlan == nil || slot.Growth != "ready" {
		t.Fatalf("expected online growth plan: %+v", slot)
	}
	stale := *slot.GrowthPlan
	run(stale, false, nil, false, mountNotSent, false, nil)
	run(stale, true, func(context.Context) error { return ErrConflict }, false, "", false, ErrConflict)
	run(stale, true, func(ctx context.Context) error {
		if err := os.Truncate(image, 96<<20); err != nil {
			return err
		}
		out, err := exec.CommandContext(ctx, "losetup", "--set-capacity", device).CombinedOutput()
		if err != nil {
			t.Logf("refreshing loop capacity: %s", out)
		}
		return err
	}, false, "", false, ErrConflict)
	slot = snapshot()
	if slot.GrowthPlan == nil || slot.GrowthPlan.SHA256 == stale.SHA256 {
		t.Fatalf("capacity drift did not replace plan: %+v", slot)
	}
	current := *slot.GrowthPlan
	growth, valid := parseMountGrowth(current.Manifest)
	if !valid || growth.BeforeBytes != 32<<20 || growth.TargetBytes != 96<<20 {
		t.Fatalf("wrong growth proposal: %+v", growth)
	}
	run(current, true, gate, false, volumeGrown, true, nil)
	run(current, false, nil, true, volumeGrown, false, nil)
	run(current, true, gate, false, "", false, ErrConflict)
	slot = snapshot()
	if slot.GrowthPlan != nil || slot.Growth != "full" {
		t.Fatalf("finished volume still offers growth: %+v", slot)
	}
	var actual syscall.Statfs_t
	if err := syscall.Statfs(target, &actual); err != nil || actual.Blocks <= initial.Blocks {
		t.Fatalf("mounted capacity failed to increase: %d <= %d: %v", actual.Blocks, initial.Blocks, err)
	}
	body, err := os.ReadFile(sample)
	if err != nil || string(body) != "verified before and after growth" {
		t.Fatalf("volume data did not survive growth: %q %v", body, err)
	}
}
