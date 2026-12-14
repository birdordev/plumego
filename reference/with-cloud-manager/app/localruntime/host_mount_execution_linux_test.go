package localruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestLiveHostVolumeMount(t *testing.T) {
	device := os.Getenv("CMP_TEST_HOST_MOUNT_DEVICE")
	uuid := os.Getenv("CMP_TEST_HOST_MOUNT_UUID")
	target := os.Getenv("CMP_TEST_HOST_MOUNT_PATH")
	if device == "" || uuid == "" || target == "" {
		t.Skip("requires a disposable ext4 loop device in a private mount namespace")
	}
	card, err := linuxHardwareIdentity()
	if err != nil {
		t.Fatal(err)
	}
	const alias = "fixture-volume"
	cfg := collectorConfig{LinuxHost: &linuxHostSource{Name: "fixture-site", SystemUUID: card,
		Filesystems:   []linuxMount{{Name: alias, Path: target}},
		ManagedMounts: []managedHostMount{{Name: alias, Device: device, UUID: uuid}}}}
	if !cfg.LinuxHost.valid() {
		t.Fatal("invalid managed mount profile")
	}
	plan := func(action string) OperationPlan {
		t.Helper()
		host, err := readLinuxHost(t.Context(), *cfg.LinuxHost)
		if err != nil || host.Host == nil || host.Host.Storage == nil || !host.valid() {
			t.Fatalf("cannot observe mount target: %v", err)
		}
		mount := host.Host.Storage.Mounts[alias]
		if mount.Plan == nil || mount.Plan.Action != action {
			t.Fatalf("mount snapshot did not offer %s: %+v", action, mount)
		}
		return *mount.Plan
	}
	gates := 0
	gate := func(context.Context) error { gates++; return nil }
	mount := Operation{OperationInput: OperationInput{ID: "fixture-mount", Plan: plan("mount")}}
	if state, sent, err := runHostMountOperation(t.Context(), cfg, mount, true, func(context.Context) error {
		return ErrConflict
	}); state != "" || sent || !errors.Is(err, ErrConflict) {
		t.Fatalf("refused write changed mount: %q %t %v", state, sent, err)
	}
	if state, sent, err := runHostMountOperation(t.Context(), cfg, mount, true, gate); state != volumeMounted || !sent || err != nil || gates != 1 {
		t.Fatalf("mount failed: %q %t %v", state, sent, err)
	}
	payload := filepath.Join(target, "fixture-payload")
	if err := os.WriteFile(payload, []byte("live volume fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	mount.WriteAuthorizedAt = &now
	if state, sent, err := runHostMountOperation(t.Context(), cfg, mount, false, nil); state != volumeMounted || sent || err != nil {
		t.Fatalf("read-only mount reconciliation failed: %q %t %v", state, sent, err)
	}
	unmount := Operation{OperationInput: OperationInput{ID: "fixture-unmount", Plan: plan("unmount")}}
	hold, err := os.Open(payload)
	if err != nil {
		t.Fatal(err)
	}
	state, sent, runErr := runHostMountOperation(t.Context(), cfg, unmount, true, gate)
	closeErr := hold.Close()
	if state != "" || !sent || !errors.Is(runErr, syscall.EBUSY) || closeErr != nil {
		t.Fatalf("busy mount should be preserved: %q %t %v %v", state, sent, runErr, closeErr)
	}
	unmount.ID = "fixture-unmount-after-release"
	unmount.Plan = plan("unmount")
	if state, sent, err := runHostMountOperation(t.Context(), cfg, unmount, true, gate); state != volumeUnmounted || !sent || err != nil {
		t.Fatalf("unmount failed: %q %t %v", state, sent, err)
	}
	unmount.WriteAuthorizedAt = &now
	if state, sent, err := runHostMountOperation(t.Context(), cfg, unmount, false, nil); state != volumeUnmounted || sent || err != nil {
		t.Fatalf("read-only unmount reconciliation failed: %q %t %v", state, sent, err)
	}
	if _, err := os.Stat(payload); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("mounted content remained visible after unmount: %v", err)
	}
	cfg.LinuxHost.ManagedMounts[0].ReadOnly = true
	mount = Operation{OperationInput: OperationInput{ID: "fixture-read-only", Plan: plan("mount")}}
	if state, sent, err := runHostMountOperation(t.Context(), cfg, mount, true, gate); state != volumeMounted || !sent || err != nil {
		t.Fatalf("read-only mount failed: %q %t %v", state, sent, err)
	}
	data, err := os.ReadFile(payload)
	if err != nil || string(data) != "live volume fixture" {
		t.Fatalf("could not read preserved volume: %q %v", data, err)
	}
	if err := os.WriteFile(payload, []byte("unexpected"), 0600); !errors.Is(err, syscall.EROFS) {
		t.Fatalf("read-only volume did not refuse a write: %v", err)
	}
	unmount = Operation{OperationInput: OperationInput{ID: "fixture-read-only-unmount", Plan: plan("unmount")}}
	if state, sent, err := runHostMountOperation(t.Context(), cfg, unmount, true, gate); state != volumeUnmounted || !sent || err != nil {
		t.Fatalf("read-only volume could not unmount: %q %t %v", state, sent, err)
	}
}
