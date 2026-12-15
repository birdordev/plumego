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

func TestLiveHostVolumeGroupLifecycle(t *testing.T) {
	tool, name := os.Getenv("CMP_VG_LIFECYCLE_TOOL"), os.Getenv("CMP_VG_LIFECYCLE_NAME")
	first, second := os.Getenv("CMP_VG_LIFECYCLE_FIRST"), os.Getenv("CMP_VG_LIFECYCLE_SECOND")
	if tool == "" || name == "" || first == "" || second == "" {
		t.Skip("requires two disposable LVM physical volumes")
	}
	lvm := func(args ...string) string {
		t.Helper()
		args = append([]string{args[0], "--devices", first + "," + second, "--nohints"}, args[1:]...)
		out, err := exec.CommandContext(t.Context(), tool, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("fixture LVM command %v: %s %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	card, err := linuxHardwareIdentity()
	if err != nil {
		t.Fatal(err)
	}
	cfg := collectorConfig{LinuxHost: &linuxHostSource{Name: "fixture-site", SystemUUID: card,
		ManagedVolumeGroups: []managedVolumeGroup{{Name: name, Desired: "present", ExtentBytes: 4 << 20, Executable: tool,
			Devices: []volumeGroupDevice{
				{Path: first, UUID: lvm("pvs", "--noheadings", "-o", "pv_uuid", first)},
				{Path: second, UUID: lvm("pvs", "--noheadings", "-o", "pv_uuid", second)},
			},
		}},
	}}
	if !cfg.LinuxHost.valid() {
		t.Fatal("invalid standalone volume group configuration")
	}
	group := &cfg.LinuxHost.ManagedVolumeGroups[0]
	snapshot := func(want, action string) *OperationPlan {
		t.Helper()
		host, err := readLinuxHost(t.Context(), *cfg.LinuxHost)
		if err != nil || !host.valid() || host.Host == nil || host.Host.Storage == nil {
			t.Fatalf("invalid host snapshot: %v", err)
		}
		entry := host.Host.Storage.VolumeGroups[name]
		if entry.State != want || action == "" && entry.Plan != nil || action != "" && (entry.Plan == nil || entry.Plan.Action != action) {
			_, err := inspectVolumeGroup(t.Context(), *group, *cfg.LinuxHost, mountGeneration())
			t.Fatalf("want %s / %s, got %+v, inspection error %v", want, action, entry, err)
		}
		return entry.Plan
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
	allow := func(context.Context) error { return nil }
	saved := group.Devices[0].UUID
	group.Devices[0].UUID = group.Devices[1].UUID
	snapshot("unavailable", "")
	group.Devices[0].UUID = saved
	create := *snapshot("absent", createVolumeGroup)
	run(create, true, func(context.Context) error { return ErrConflict }, "", false, ErrConflict)
	run(create, false, nil, "", false, nil)
	run(create, true, allow, volumeGroupCreated, true, nil)
	run(create, false, nil, volumeGroupCreated, false, nil)
	run(create, true, allow, "", false, ErrConflict)
	snapshot("present", "")
	group.Desired = "absent"
	group.UUID = lvm("vgs", "--noheadings", "-o", "vg_uuid", name)
	retire := *snapshot("present", retireVolumeGroup)
	run(retire, true, func(context.Context) error {
		lvm("lvcreate", "-an", "-n", "allocated", "-L", "8m", name)
		return nil
	}, "", false, ErrConflict)
	snapshot("in-use", "")
	run(retire, false, nil, "", false, nil)
	lvm("lvremove", "-f", name+"/allocated")
	run(retire, true, allow, "", false, ErrConflict)
	retire = *snapshot("present", retireVolumeGroup)
	run(retire, true, allow, volumeGroupRetired, true, nil)
	run(retire, false, nil, volumeGroupRetired, false, nil)
	snapshot("absent", "")
	for _, device := range group.Devices {
		if actual := lvm("pvs", "--noheadings", "-o", "pv_uuid", device.Path); actual != device.UUID {
			t.Fatalf("physical volume identity changed: got %q, want %q", actual, device.UUID)
		}
	}
}
