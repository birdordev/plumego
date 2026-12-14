package localruntime

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHostBlockDeviceObservation(t *testing.T) {
	root := t.TempDir()
	for path, body := range map[string]string{
		"disk1/dev": "8:0", "disk1/size": "8", "disk1/ro": "0", "disk1/removable": "0",
		"disk1/queue/logical_block_size": "4096",
		"disk1/part1/partition":          "1", "disk1/part1/dev": "8:1", "disk1/part1/size": "4", "disk1/part1/ro": "1",
		"disk1/badpart/partition": "2", "disk1/badpart/dev": "8:2", "disk1/badpart/size": "9007199254740991", "disk1/badpart/ro": "0",
	} {
		target := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	disks := readHostBlockDevices(t.Context(), []string{"disk1", "missing"}, root)
	device := disks["disk1"]
	if device == nil || device.SizeBytes != 4096 || device.LogicalBlockSize == nil || *device.LogicalBlockSize != 4096 ||
		device.Removable == nil || *device.Removable || device.ReadOnly || !device.Partial || len(device.Partitions) != 1 ||
		device.Partitions[0].SizeBytes != 2048 || !device.Partitions[0].ReadOnly || disks["missing"] != nil {
		t.Fatalf("wrong disk data: %+v", device)
	}
	storage := HostStorage{Devices: disks, Mounts: map[string]HostMount{
		"root": {State: "mounted", Filesystem: "ext4", Device: "part1", Number: "8:1", ReadOnly: &device.Partitions[0].ReadOnly},
	}}
	if !storage.valid() || blockDeviceNames(disks)["8:1"] != "part1" {
		t.Fatal("valid partition relation rejected")
	}
	storage.Mounts["root"] = HostMount{State: "mounted", Filesystem: "ext4", Device: "unseen", Number: "8:1", ReadOnly: &device.ReadOnly}
	if storage.valid() {
		t.Fatal("invalid partition relation accepted")
	}
}

func TestMountBindingAccessAndAmbiguity(t *testing.T) {
	targets := []linuxMount{{Name: "root", Path: "/root"}, {Name: "app", Path: "/app archive"}, {Name: "stack", Path: "/stack"}}
	mounts := mountBindings([]byte("2 1 8:1 / /root rw shared:1 - ext4 /dev/disk ro\n"+
		"3 2 0:9 / /app\\040archive ro - tmpfs tmpfs rw\n"+
		"4 2 0:9 / /stack rw - tmpfs tmpfs rw\n5 4 0:10 / /stack rw - tmpfs tmpfs rw\n"), targets)
	if !mounts["/root"].readOnly || mounts["/root"].number != "8:1" || !mounts["/app archive"].readOnly ||
		mounts["/stack"].id != "" {
		t.Fatalf("mount mode or stacked mount misclassified: %+v", mounts)
	}
}
