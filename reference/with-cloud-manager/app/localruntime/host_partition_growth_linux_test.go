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

func TestGrowthGPTRejectsAmbiguousDisks(t *testing.T) {
	const tableID = "8345d117-e73f-44e9-8216-babe450f0624"
	const partID = "184f64ca-31c1-4976-8ac8-4a5aa9f701e1"
	const dataType = "0FC63DAF-8483-4772-8E79-3D69D8477DE4"
	table := growthGPT{Label: "gpt", Unit: "sectors", Device: pinnedPartitionDisk, ID: tableID,
		First: 2048, Last: 131038, SectorSize: 512,
		Partitions: []growthGPTPart{{Start: 2048, Size: 65536, Type: dataType, UUID: "184F64CA-31C1-4976-8AC8-4A5AA9F701E1"}}}
	if err := table.validate(tableID, 64<<20); err != nil {
		t.Fatal(err)
	}
	if err := table.validate(partID, 64<<20); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted a different disk id: %v", err)
	}
	table.Partitions = append(table.Partitions, table.Partitions[0])
	if err := table.validate(tableID, 64<<20); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted a shared disk: %v", err)
	}
}

func TestLiveHostGPTPartitionGrowth(t *testing.T) {
	disk, id, device := os.Getenv("CMP_TEST_GPT_DISK"), os.Getenv("CMP_TEST_GPT_TABLE_UUID"), os.Getenv("CMP_TEST_HOST_MOUNT_DEVICE")
	uuid, target, image := os.Getenv("CMP_TEST_HOST_MOUNT_UUID"), os.Getenv("CMP_TEST_HOST_MOUNT_PATH"), os.Getenv("CMP_TEST_GPT_IMAGE")
	if disk == "" || id == "" || device == "" || uuid == "" || target == "" || image == "" {
		t.Skip("requires a disposable single-partition GPT loop disk and ext4 data volume")
	}
	card, err := linuxHardwareIdentity()
	if err != nil {
		t.Fatal(err)
	}
	const alias = "fixture-volume"
	cfg := collectorConfig{LinuxHost: &linuxHostSource{Name: "fixture-site", SystemUUID: card,
		Filesystems: []linuxMount{{Name: alias, Path: target}},
		ManagedMounts: []managedHostMount{{Name: alias, Device: device, UUID: uuid, ManageGrowth: true,
			PartitionGrowth: &managedPartitionGrowth{Disk: disk, TableUUID: id}}}}}
	if !cfg.LinuxHost.valid() {
		t.Fatal("invalid fixture site configuration")
	}
	snapshot := func() HostMount {
		t.Helper()
		host, err := readLinuxHost(t.Context(), *cfg.LinuxHost)
		if err != nil || !host.valid() || host.Host == nil || host.Host.Storage == nil {
			t.Fatalf("missing host snapshot: %v", err)
		}
		return host.Host.Storage.Mounts[alias]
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
			t.Fatalf("%s: got %q %t %v, want %q %t %v", plan.Action, state, sent, err, wantState, wantSent, wantErr)
		}
	}
	slot := snapshot()
	if slot.Plan == nil || slot.GrowthPlan == nil || slot.GrowthPlan.Action != growPartition {
		t.Fatalf("unmounted partition did not offer growth: %+v", slot)
	}
	first := *slot.GrowthPlan
	run(first, false, nil, false, mountNotSent, false, nil)
	run(first, true, func(context.Context) error { return ErrConflict }, false, "", false, ErrConflict)
	run(*slot.Plan, true, gate, false, volumeMounted, true, nil)
	t.Cleanup(func() {
		if err := syscall.Unmount(target, 0); err != nil && !errors.Is(err, syscall.EINVAL) {
			t.Error(err)
		}
	})
	data := filepath.Join(target, "partition-growth-payload")
	if err := os.WriteFile(data, []byte("GPT expansion preserved the filesystem"), 0600); err != nil {
		t.Fatal(err)
	}
	run(first, true, gate, false, "", false, ErrConflict)
	slot = snapshot()
	if slot.Plan == nil || slot.GrowthPlan != nil {
		t.Fatalf("mounted partition offered an unsafe growth plan: %+v", slot)
	}
	run(*slot.Plan, true, gate, false, volumeUnmounted, true, nil)
	slot = snapshot()
	if slot.GrowthPlan == nil {
		t.Fatalf("partition did not offer growth after unmount: %+v", slot)
	}
	run(*slot.GrowthPlan, true, func(ctx context.Context) error {
		if err := os.Truncate(image, 96<<20); err != nil {
			return err
		}
		out, err := exec.CommandContext(ctx, "losetup", "--set-capacity", disk).CombinedOutput()
		if err != nil {
			t.Logf("refreshing loop capacity: %s", out)
		}
		return err
	}, false, "", false, ErrConflict)
	slot = snapshot()
	if slot.GrowthPlan == nil {
		t.Fatalf("resized disk did not offer a partition growth plan: %+v", slot)
	}
	grow := *slot.GrowthPlan
	request, valid := parseMountGrowth(grow.Manifest)
	if !valid || request.BeforeBytes != 32<<20 || request.TargetBytes != 94<<20 {
		t.Fatalf("unexpected approved partition sectors: %+v", request)
	}
	run(grow, true, gate, false, partitionGrown, true, nil)
	run(grow, false, nil, true, partitionGrown, false, nil)
	run(grow, true, gate, false, "", false, ErrConflict)
	if out, err := exec.CommandContext(t.Context(), sfdisk, "--verify", disk).CombinedOutput(); err != nil {
		t.Fatalf("GPT verification failed: %s %v", out, err)
	}
	slot = snapshot()
	if slot.Plan == nil || slot.GrowthPlan != nil || slot.Growth != "full" {
		t.Fatalf("retained expanded partition did not match snapshot: %+v", slot)
	}
	run(*slot.Plan, true, gate, false, volumeMounted, true, nil)
	slot = snapshot()
	if slot.GrowthPlan == nil || slot.GrowthPlan.Action != growMount {
		t.Fatalf("expanded partition did not yield a filesystem growth plan: %+v", slot)
	}
	run(*slot.GrowthPlan, true, gate, false, volumeGrown, true, nil)
	body, err := os.ReadFile(data)
	if err != nil || string(body) != "GPT expansion preserved the filesystem" {
		t.Fatalf("existing volume data did not survive partition and filesystem growth: %q %v", body, err)
	}
}
