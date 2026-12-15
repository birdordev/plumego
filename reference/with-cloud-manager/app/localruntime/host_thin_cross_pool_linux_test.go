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

func TestLiveHostThinCrossPoolRestore(t *testing.T) {
	tool, name, device := os.Getenv("CMP_POOL_COPY_TOOL"), os.Getenv("CMP_POOL_COPY_VG"), os.Getenv("CMP_POOL_COPY_DEVICE")
	if tool == "" || name == "" || device == "" {
		t.Skip("requires two disposable LVM thin pools and an active origin volume")
	}
	sourceGroup, sourceDevice := os.Getenv("CMP_POOL_COPY_SOURCE_VG"), os.Getenv("CMP_POOL_COPY_SOURCE_DEVICE")
	sourcePool := "source-pool"
	devices := device
	if sourceGroup == "" {
		sourceGroup = name
	} else {
		if sourceDevice == "" {
			t.Fatal("missing source physical volume")
		}
		devices += "," + sourceDevice
		sourcePool = "target-pool"
	}
	lvm := func(args ...string) string {
		t.Helper()
		args = append([]string{args[0], "--devices", devices, "--nohints"}, args[1:]...)
		out, err := exec.CommandContext(t.Context(), tool, args...).Output()
		if err != nil {
			if failure, ok := err.(*exec.ExitError); ok {
				t.Logf("LVM stderr: %s", failure.Stderr)
			}
			t.Fatalf("fixture command %v: %s %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	openVolume := func(vg, nameInGroup string, flags int) *os.File {
		t.Helper()
		f, err := os.OpenFile(filepath.Join("/dev", vg, nameInGroup), flags, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := f.Close(); err != nil {
				t.Error(err)
			}
		})
		return f
	}
	writeVersion := func(file *os.File, value string, offset int64) {
		t.Helper()
		if _, err := file.WriteAt([]byte(value), offset); err != nil {
			t.Fatal(err)
		}
		if err := file.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	readVersion := func(file *os.File, want string, offset int64) {
		t.Helper()
		buf := make([]byte, len(want))
		if _, err := file.ReadAt(buf, offset); err != nil || string(buf) != want {
			t.Fatalf("%s at %d: read %q %v, want %q", file.Name(), offset, buf, err, want)
		}
	}
	const MiB = 1 << 20
	const sourceName, targetName = "recovery-point", "restored"
	origin := openVolume(sourceGroup, "original", os.O_RDWR)
	writeVersion(origin, "version=0001", 4096)
	writeVersion(origin, "tail=preserved", 15*MiB)
	lvm("lvcreate", "--snapshot", "--name", sourceName, "--permission", "r", "--activate", "n", sourceGroup+"/original")
	writeVersion(origin, "version=0002", 4096)
	card, err := linuxHardwareIdentity()
	if err != nil {
		t.Fatal(err)
	}
	newGroup := func(vg, pv string) managedVolumeGroup {
		return managedVolumeGroup{Name: vg, Desired: "present", UUID: lvm("vgs", "--noheadings", "-o", "vg_uuid", vg),
			ExtentBytes: 4 * MiB, Executable: tool, Devices: []volumeGroupDevice{{Path: pv, UUID: lvm("pvs", "--noheadings", "-o", "pv_uuid", pv)}}}
	}
	intent := managedCrossPoolRestore{Name: targetName, Source: sourceName, SourceUUID: lvm("lvs", "--noheadings", "-o", "lv_uuid", sourceGroup+"/"+sourceName),
		SourcePool: sourcePool, SourcePoolUUID: lvm("lvs", "--noheadings", "-o", "lv_uuid", sourceGroup+"/"+sourcePool),
		TargetPool: "target-pool", TargetPoolUUID: lvm("lvs", "--noheadings", "-o", "lv_uuid", name+"/target-pool")}
	targetProfile := newGroup(name, device)
	cfg := collectorConfig{LinuxHost: &linuxHostSource{Name: "fixture-site", SystemUUID: card, ManagedVolumeGroups: []managedVolumeGroup{targetProfile}}}
	if sourceGroup != name {
		profile := newGroup(sourceGroup, sourceDevice)
		intent.SourceGroup, intent.SourceGroupUUID = profile.Name, profile.UUID
		cfg.LinuxHost.ManagedVolumeGroups = append(cfg.LinuxHost.ManagedVolumeGroups, profile)
	}
	cfg.LinuxHost.ManagedVolumeGroups[0].CrossPoolRestores = []managedCrossPoolRestore{intent}
	if !cfg.LinuxHost.valid() {
		t.Fatal("invalid fixture")
	}
	snapshot := func(target, want string, plan bool) HostCrossPoolRestore {
		t.Helper()
		host, err := readLinuxHost(t.Context(), *cfg.LinuxHost)
		if err != nil || !host.valid() || host.Host == nil || host.Host.Storage == nil {
			t.Fatalf("invalid host snapshot: %v", err)
		}
		entry := host.Host.Storage.VolumeGroups[name].CrossPoolRestores[target]
		if entry.State != want || (entry.Plan != nil) != plan {
			t.Fatalf("want restore %s / %t, got %+v", want, plan, entry)
		}
		return entry
	}
	run := func(ctx context.Context, p OperationPlan, execute bool, gate operationGate, want string, dispatched bool, wantErr error) {
		t.Helper()
		now := time.Now()
		op := Operation{OperationInput: OperationInput{ID: "fixture", Plan: p}, WriteAuthorizedAt: &now}
		state, sent, err := runHostMountOperation(ctx, cfg, op, execute, gate)
		if state != want || sent != dispatched || !errors.Is(err, wantErr) {
			t.Fatalf("%s: got %q %t %v, want %q %t %v", p.Action, state, sent, err, want, dispatched, wantErr)
		}
	}
	snapshot(targetName, "blocked", false)
	lvm("lvchange", "--ignoreactivationskip", "--activate", "y", sourceGroup+"/"+sourceName)
	sourceView := openVolume(sourceGroup, sourceName, os.O_RDONLY)
	lvm("lvcreate", "--type", "thin", "--thinpool", name+"/target-pool", "--name", "reserved", "-V", "120m", "-an")
	snapshot(targetName, "blocked", false)
	lvm("lvremove", "-f", name+"/reserved")
	plan := *snapshot(targetName, "ready", true).Plan
	run(t.Context(), plan, true, func(context.Context) error { return ErrConflict }, "", false, ErrConflict)
	run(t.Context(), plan, true, func(context.Context) error {
		lvm("lvchange", "--addtag", "changed", sourceGroup+"/"+sourceName)
		return nil
	}, "", false, ErrConflict)
	plan = *snapshot(targetName, "ready", true).Plan
	allow := func(context.Context) error { return nil }
	run(t.Context(), plan, true, allow, thinCrossPoolRestored, true, nil)
	run(t.Context(), plan, false, nil, thinCrossPoolRestored, false, nil)
	run(t.Context(), plan, true, allow, "", false, ErrConflict)
	snapshot(targetName, "complete", false)
	lvm("lvchange", "--ignoreactivationskip", "--activate", "y", name+"/"+targetName)
	target := openVolume(name, targetName, os.O_RDWR)
	snapshot(targetName, "complete", false)
	run(t.Context(), plan, false, nil, thinCrossPoolRestored, false, nil)
	readVersion(target, "version=0001", 4096)
	readVersion(target, "tail=preserved", 15*MiB)
	readVersion(target, "\x00\x00\x00\x00", 8*MiB)
	writeVersion(target, "version=0003", 4096)
	readVersion(target, "version=0003", 4096)
	readVersion(sourceView, "version=0001", 4096)
	readVersion(origin, "version=0002", 4096)
	group := &cfg.LinuxHost.ManagedVolumeGroups[0]
	incomplete := group.CrossPoolRestores[0]
	incomplete.Name = "interrupted"
	group.CrossPoolRestores = append(group.CrossPoolRestores, incomplete)
	pending := *snapshot(incomplete.Name, "ready", true).Plan
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	fixture := filepath.Dir(tool)
	if err := os.WriteFile(filepath.Join(fixture, "arm"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		deadline := time.NewTimer(4 * time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				_, err := os.Stat(filepath.Join(fixture, "activated"))
				if err == nil {
					stop()
					done <- os.WriteFile(filepath.Join(fixture, "release"), nil, 0600)
					return
				}
				if !errors.Is(err, os.ErrNotExist) {
					stop()
					done <- err
					return
				}
			case <-deadline.C:
				stop()
				done <- context.DeadlineExceeded
				return
			}
		}
	}()
	run(ctx, pending, true, allow, "", true, context.Canceled)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	snapshot(incomplete.Name, "incomplete", false)
	run(t.Context(), pending, false, nil, "", false, nil)
	if active := lvm("lvs", "--noheadings", "-o", "lv_active", name+"/"+incomplete.Name); active != "" {
		t.Fatalf("interrupted target is still active: %q", active)
	}
	if sourceGroup != name {
		// A finished copy remains identifiable without access to the original group.
		cfg.LinuxHost.ManagedVolumeGroups[1].Executable = filepath.Join(fixture, "unavailable-lvm")
		snapshot(targetName, "complete", false)
		run(t.Context(), plan, false, nil, thinCrossPoolRestored, false, nil)
	}
}
