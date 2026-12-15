package localruntime

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestLiveHostGPTOnlineGrowth(t *testing.T) {
	disk, id := os.Getenv("CMP_TEST_GPT_DISK"), os.Getenv("CMP_TEST_GPT_TABLE_UUID")
	device, uuid := os.Getenv("CMP_TEST_HOST_MOUNT_DEVICE"), os.Getenv("CMP_TEST_HOST_MOUNT_UUID")
	target, neighbor := os.Getenv("CMP_TEST_HOST_MOUNT_PATH"), os.Getenv("CMP_TEST_GPT_SIBLING")
	neighborPath := os.Getenv("CMP_TEST_GPT_SIBLING_PATH")
	if disk == "" || id == "" || device == "" || uuid == "" || target == "" || neighbor == "" || neighborPath == "" {
		t.Skip("requires a disposable GPT loop disk with adjacent ext4 volumes")
	}
	card, err := linuxHardwareIdentity()
	if err != nil {
		t.Fatal(err)
	}
	const alias = "fixture-volume"
	profile := managedHostMount{Name: alias, Device: device, UUID: uuid, path: target, ManageGrowth: true,
		PartitionGrowth: &managedPartitionGrowth{Disk: disk, TableUUID: id, Online: true}}
	cfg := collectorConfig{LinuxHost: &linuxHostSource{Name: "fixture-site", SystemUUID: card,
		Filesystems: []linuxMount{{Name: alias, Path: target}}, ManagedMounts: []managedHostMount{profile}}}
	if !cfg.LinuxHost.valid() {
		t.Fatal("fixture site is invalid")
	}
	gate := func(context.Context) error { return nil }
	run := func(plan OperationPlan, execute, authorized bool, wantState string, wantSent bool, wantErr error) {
		t.Helper()
		op := Operation{OperationInput: OperationInput{ID: "fixture", Plan: plan}}
		if authorized {
			at := time.Now()
			op.WriteAuthorizedAt = &at
		}
		state, sent, err := runHostMountOperation(t.Context(), cfg, op, execute, gate)
		if state != wantState || sent != wantSent || !errors.Is(err, wantErr) {
			t.Fatalf("%s got %q %t %v, want %q %t %v", plan.Action, state, sent, err, wantState, wantSent, wantErr)
		}
	}
	snapshot := func() HostMount {
		t.Helper()
		host, err := readLinuxHost(t.Context(), *cfg.LinuxHost)
		if err != nil || !host.valid() || host.Host == nil || host.Host.Storage == nil {
			t.Fatalf("no host snapshot: %v", err)
		}
		return host.Host.Storage.Mounts[alias]
	}
	mountTestSibling(t, neighbor, neighborPath)
	neighborEvidence := holdOnlinePartitionData(t, neighborPath, "neighbor")
	slot := snapshot()
	if slot.Plan == nil || slot.Plan.Action != "mount" {
		t.Fatal("expected mount plan")
	}
	run(*slot.Plan, true, false, volumeMounted, true, nil)
	t.Cleanup(func() {
		if err := syscall.Unmount(target, 0); err != nil {
			t.Error(err)
		}
	})
	targetEvidence := holdOnlinePartitionData(t, target, "target")
	slot = snapshot()
	if slot.GrowthPlan == nil || slot.GrowthPlan.Action != growPartitionOnline || slot.State != "mounted" {
		t.Fatalf("mounted ext4 did not offer online partition growth: %+v", slot)
	}
	online := *slot.GrowthPlan
	growth, valid := parseMountGrowth(online.Manifest)
	if !valid || growth.BeforeBytes != 32<<20 || growth.TargetBytes != 64<<20 {
		t.Fatalf("online growth escaped adjacent partition boundary: %+v", growth)
	}
	if os.Getenv("CMP_TEST_GPT_PARTIAL") == "1" {
		writePartialOnlineGPT(t, profile, growth)
		run(online, false, true, "", false, ErrConflict)
		run(online, true, false, "", false, ErrConflict)
		slot = snapshot()
		if slot.GrowthPlan == nil || slot.GrowthPlan.Action != refreshPartitionCapacity {
			t.Fatalf("GPT/kernel divergence did not offer a distinct refresh plan: %+v", slot)
		}
		refresh := *slot.GrowthPlan
		readbackBefore := gptMetadata(t, disk)
		backup, err := os.OpenFile(disk, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		end, err := backup.Seek(0, io.SeekEnd)
		if err != nil {
			t.Fatal(errors.Join(err, backup.Close()))
		}
		var signature [1]byte
		if _, err := backup.ReadAt(signature[:], end-512); err != nil {
			t.Fatal(errors.Join(err, backup.Close()))
		}
		if _, err := backup.WriteAt([]byte{0}, end-512); err != nil {
			t.Fatal(errors.Join(err, backup.Close()))
		}
		slot = snapshot()
		if slot.GrowthPlan != nil {
			t.Errorf("corrupt backup GPT still offered a recovery: %+v", slot)
		}
		_, err = backup.WriteAt(signature[:], end-512)
		if err := errors.Join(err, backup.Sync(), backup.Close()); err != nil {
			t.Fatal(err)
		}
		run(refresh, false, true, "", false, nil)
		run(refresh, true, false, partitionRefreshed, true, nil)
		run(refresh, false, true, partitionRefreshed, false, nil)
		if gptMetadata(t, disk) != readbackBefore {
			t.Fatal("kernel-only refresh changed the GPT on disk")
		}
		run(online, false, true, partitionGrown, false, nil)
		slot = snapshot()
		if slot.GrowthPlan == nil || slot.GrowthPlan.Action != growMount {
			t.Fatalf("recovered partition did not offer follow-up ext4 growth: %+v", slot)
		}
		run(*slot.GrowthPlan, true, false, volumeGrown, true, nil)
	} else {
		run(online, true, false, partitionGrown, true, nil)
		run(online, false, true, partitionGrown, false, nil)
		slot = snapshot()
		if slot.GrowthPlan == nil || slot.GrowthPlan.Action != growMount {
			t.Fatalf("online partition growth did not offer the follow-up ext4 growth: %+v", slot)
		}
		run(*slot.GrowthPlan, true, false, volumeGrown, true, nil)
	}
	targetEvidence()
	neighborEvidence()
}

func holdOnlinePartitionData(t *testing.T, path, content string) func() {
	t.Helper()
	sample := filepath.Join(path, "online-growth-payload")
	if err := os.WriteFile(sample, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(sample)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	})
	return func() {
		t.Helper()
		body := make([]byte, len(content))
		if _, err := file.ReadAt(body, 0); err != nil || string(body) != content {
			t.Fatalf("existing file descriptor failed after growth: %q %v", body, err)
		}
		fresh, err := os.Stat(sample)
		pinned, pinErr := file.Stat()
		if err != nil || pinErr != nil || !os.SameFile(fresh, pinned) {
			t.Fatalf("mounted path no longer resolves to its open file: %v %v", err, pinErr)
		}
	}
}

func writePartialOnlineGPT(t *testing.T, profile managedHostMount, growth mountGrowth) {
	t.Helper()
	disk, stat, err := openGrowthDisk(t.Context(), profile.PartitionGrowth.Disk, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := disk.Close(); err != nil {
			t.Error(err)
		}
	}()
	before, err := observePartitionGrowth(t.Context(), profile, disk, stat, false, partitionKernelTransition{})
	if err != nil {
		t.Fatal(err)
	}
	if sent, err := writeGrowthGPT(t.Context(), disk, before.number, growth.TargetBytes/before.sector, true); err != nil || !sent {
		t.Fatalf("could not stage a partial GPT write: %t %v", sent, err)
	}
	device, _, _, err := openMountDevice(profile)
	if err != nil {
		t.Fatal(err)
	}
	bytes, seekErr := device.Seek(0, io.SeekEnd)
	if err := errors.Join(seekErr, device.Close()); err != nil || bytes != growth.BeforeBytes {
		t.Fatalf("kernel already refreshed after writing GPT: %d %v", bytes, err)
	}
}

func gptMetadata(t *testing.T, path string) string {
	t.Helper()
	disk, _, err := openGrowthDisk(t.Context(), path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := disk.Close(); err != nil {
			t.Error(err)
		}
	}()
	table, err := readGrowthGPT(t.Context(), disk)
	if err != nil {
		t.Fatal(err)
	}
	size, err := disk.Seek(0, io.SeekEnd)
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := verifiedPartitionTable(disk, table, size)
	if err != nil {
		t.Fatal(err)
	}
	return metadata
}
