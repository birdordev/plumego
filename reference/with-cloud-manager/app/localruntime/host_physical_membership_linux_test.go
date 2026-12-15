package localruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestLiveHostPhysicalMembership(t *testing.T) {
	device, uuid := os.Getenv("CMP_VG_LV_BLOCK"), os.Getenv("CMP_VG_FS_UUID")
	target, first, second := os.Getenv("CMP_VG_TARGET"), os.Getenv("CMP_VG_FIRST"), os.Getenv("CMP_VG_SECOND")
	tool := os.Getenv("CMP_VG_TOOL")
	if device == "" || uuid == "" || target == "" || first == "" || second == "" || tool == "" {
		t.Skip("requires a disposable LVM group and an initialized orphan PV")
	}
	card, err := linuxHardwareIdentity()
	if err != nil {
		t.Fatal(err)
	}
	const alias = "fixture-volume"
	membership := &managedPhysicalMembership{Device: second, UUID: os.Getenv("CMP_VG_SECOND_UUID"), Desired: "attached", Initialize: os.Getenv("CMP_VG_INIT") != ""}
	logical := &managedLogicalGrowth{Group: os.Getenv("CMP_VG_NAME"), GroupUUID: os.Getenv("CMP_VG_UUID"),
		Volume: "volume", VolumeUUID: os.Getenv("CMP_VG_LV_UUID"), PhysicalDevices: []string{first, second},
		TargetBytes: 64 << 20, Executable: tool, Membership: membership}
	cfg := collectorConfig{LinuxHost: &linuxHostSource{Name: "fixture-site", SystemUUID: card,
		Filesystems:   []linuxMount{{Name: alias, Path: target}},
		ManagedMounts: []managedHostMount{{Name: alias, Device: device, UUID: uuid, ManageGrowth: true, LogicalGrowth: logical}}}}
	if !cfg.LinuxHost.valid() {
		t.Fatal("invalid LVM membership configuration")
	}
	snapshot := func() HostMount {
		t.Helper()
		host, err := readLinuxHost(t.Context(), *cfg.LinuxHost)
		if err != nil || !host.valid() || host.Host == nil || host.Host.Storage == nil {
			t.Fatalf("invalid host snapshot: %v", err)
		}
		return host.Host.Storage.Mounts[alias]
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
	slot := snapshot()
	if slot.Plan == nil || slot.Plan.Action != "mount" || slot.MembershipPlan != nil {
		t.Fatalf("unexpected pre-mount snapshot: %+v", slot)
	}
	run(*slot.Plan, true, gate, volumeMounted, true, nil)
	t.Cleanup(func() {
		if err := syscall.Unmount(target, 0); err != nil {
			t.Error(err)
		}
	})
	checkData := holdOnlinePartitionData(t, target, "volume survived membership changes")
	slot = snapshot()
	if os.Getenv("CMP_VG_INIT") == "signed" {
		if slot.MembershipPlan != nil || slot.Membership != "unavailable" {
			t.Fatalf("disk with a filesystem signature offered initialization: %+v", slot)
		}
		checkData()
		return
	}
	if membership.Initialize {
		if slot.MembershipPlan == nil || slot.MembershipPlan.Action != initializePhysicalVolume || slot.Membership != "uninitialized" {
			t.Fatalf("blank approved disk did not offer initialization: %+v", slot)
		}
		init := *slot.MembershipPlan
		writeMarker := func(octet byte) error {
			file, err := os.OpenFile(second, os.O_RDWR, 0)
			if err != nil {
				return err
			}
			_, err = file.WriteAt([]byte{octet}, 1<<20)
			return errors.Join(err, file.Sync(), file.Close())
		}
		run(init, true, func(context.Context) error { return writeMarker(1) }, "", false, ErrConflict)
		slot = snapshot()
		if slot.MembershipPlan != nil {
			t.Fatalf("unknown bytes in metadata area still offered initialization: %+v", slot)
		}
		if err := writeMarker(0); err != nil {
			t.Fatal(err)
		}
		run(init, true, gate, physicalVolumeInitialized, true, nil)
		run(init, false, nil, physicalVolumeInitialized, false, nil)
		run(init, true, gate, "", false, ErrConflict)
		slot = snapshot()
	}
	if slot.Membership != "detached" || slot.MembershipPlan == nil || slot.MembershipPlan.Action != attachPhysicalVolume {
		t.Fatalf("no attach plan for initialized orphan: %+v", slot)
	}
	attach := *slot.MembershipPlan
	run(attach, true, func(context.Context) error { return ErrConflict }, "", false, ErrConflict)
	run(attach, true, gate, physicalVolumeAttached, true, nil)
	run(attach, false, nil, physicalVolumeAttached, false, nil)
	slot = snapshot()
	if slot.Membership != "attached" || slot.MembershipPlan != nil || slot.GrowthPlan == nil {
		t.Fatalf("attached member did not leave volume growth available: %+v", slot)
	}
	membership.Desired, membership.Initialize = "detached", false
	slot = snapshot()
	if slot.MembershipPlan == nil || slot.MembershipPlan.Action != detachPhysicalVolume {
		t.Fatalf("unused member did not offer detach: %+v", slot)
	}
	detach := *slot.MembershipPlan
	lvm := func(args ...string) {
		t.Helper()
		if output, err := exec.CommandContext(t.Context(), tool, args...).CombinedOutput(); err != nil {
			t.Fatalf("fixture LVM command failed: %s %v", output, err)
		}
	}
	canonical, err := filepath.EvalSymlinks(second)
	if err != nil {
		t.Fatal(err)
	}
	lvm("lvcreate", "--devices", first+","+canonical, "--nohints", "-an", "-n", "allocated", "-L", "8m", logical.Group, canonical)
	run(detach, true, gate, "", false, ErrConflict)
	slot = snapshot()
	if slot.Membership != "attached" || slot.MembershipPlan != nil {
		t.Fatalf("allocated member offered detach: %+v", slot)
	}
	lvm("lvremove", "--devices", first+","+canonical, "--nohints", "-f", logical.Group+"/allocated")
	slot = snapshot()
	if slot.MembershipPlan == nil || slot.MembershipPlan.SHA256 == detach.SHA256 {
		t.Fatalf("absence of fresh detach plan: %+v", slot)
	}
	detach = *slot.MembershipPlan
	run(detach, true, gate, physicalVolumeDetached, true, nil)
	run(detach, false, nil, physicalVolumeDetached, false, nil)
	slot = snapshot()
	if slot.Membership != "detached" || slot.MembershipPlan != nil || slot.GrowthPlan == nil {
		t.Fatalf("unexpected post-detach state: %+v", slot)
	}
	checkData()
}
