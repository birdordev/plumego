package localruntime

import (
	"encoding/json"
	"os"
	"testing"
)

func TestLiveLinuxHostDetails(t *testing.T) {
	output := os.Getenv("CMP_LIVE_HOST_DETAILS_OUTPUT")
	disk := os.Getenv("CMP_LIVE_HOST_DETAILS_DISK")
	if output == "" || disk == "" {
		t.Skip("requires an isolated Linux host with the test systemd service")
	}
	card, err := linuxHardwareIdentity()
	if err != nil {
		t.Fatal(err)
	}
	source := linuxHostSource{Name: "linux-fixture", SystemUUID: card,
		Disks: []string{disk}, Interfaces: []string{"eth0"}, Filesystems: []linuxMount{{Name: "root", Path: "/"}},
		Services: []string{"host-telemetry-fixture.service", "nonexistent-host-fixture.service"}}
	if !source.valid() {
		t.Fatal("invalid native fixture configuration")
	}
	host, err := readLinuxHost(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	if !host.valid() || host.Host == nil || host.Host.Load == nil || host.Host.Swap == nil ||
		host.Host.Disks[disk] == nil || host.Host.Interfaces["eth0"] == nil ||
		host.Host.Filesystems["root"] == nil || host.Host.Filesystems["root"].TotalInodes == 0 {
		t.Fatalf("native observations incomplete: %+v", host.Host)
	}
	if host.Host.Services["host-telemetry-fixture.service"] != "active" || host.Host.Services["nonexistent-host-fixture.service"] != "unavailable" {
		t.Fatalf("unexpected native service status: %+v", host.Host.Services)
	}
	data, err := json.Marshal(host.Host)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLiveLinuxHostPressure(t *testing.T) {
	output := os.Getenv("CMP_LIVE_HOST_PRESSURE_OUTPUT")
	if output == "" {
		t.Skip("requires a Linux host with readable DMI UUID and PSI")
	}
	card, err := linuxHardwareIdentity()
	if err != nil {
		t.Fatal(err)
	}
	host, err := readLinuxHost(t.Context(), linuxHostSource{Name: "linux-fixture", SystemUUID: card})
	if err != nil {
		t.Fatal(err)
	}
	details := host.Host
	if !host.valid() || details == nil || details.Tasks == nil || details.Pressure["cpu"].Some == nil ||
		details.Pressure["memory"].Some == nil || details.Pressure["memory"].Full == nil ||
		details.Pressure["io"].Some == nil || details.Pressure["io"].Full == nil {
		t.Fatalf("native task counts or PSI missing: %+v", details)
	}
	data, err := json.Marshal(details)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLiveLinuxHostProcesses(t *testing.T) {
	output := os.Getenv("CMP_LIVE_HOST_PROCESSES_OUTPUT")
	if output == "" {
		t.Skip("requires a Linux host with readable DMI UUID")
	}
	card, err := linuxHardwareIdentity()
	if err != nil {
		t.Fatal(err)
	}
	process := "plm-proc-check"
	host, err := readLinuxHost(t.Context(), linuxHostSource{Name: "linux-fixture", SystemUUID: card, Processes: []string{process, "systemd"}})
	if err != nil {
		t.Fatal(err)
	}
	if !host.valid() || host.Host == nil || host.Host.Processes == nil || host.Host.Processes.State == "unavailable" {
		t.Fatalf("invalid native process snapshot: %+v", host.Host)
	}
	for _, item := range host.Host.Processes.Items {
		if item.PID == int64(os.Getpid()) && item.Name == process && item.Threads > 0 && item.CPUMilli != nil {
			data, err := json.Marshal(host.Host.Processes)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(output, data, 0600); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("missing actual test process in snapshot: %+v", host.Host.Processes.Items)
}

func TestLiveLinuxHostStorage(t *testing.T) {
	output := os.Getenv("CMP_LIVE_HOST_STORAGE_OUTPUT")
	disk := os.Getenv("CMP_LIVE_HOST_STORAGE_DISK")
	if output == "" || disk == "" {
		t.Skip("requires a Linux host with a known root block device")
	}
	card, err := linuxHardwareIdentity()
	if err != nil {
		t.Fatal(err)
	}
	host, err := readLinuxHost(t.Context(), linuxHostSource{Name: "linux-fixture", SystemUUID: card,
		Disks: []string{disk}, Filesystems: []linuxMount{{Name: "root", Path: "/"}, {Name: "missing", Path: "/unknown-mount"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !host.valid() || host.Host == nil || host.Host.Storage == nil {
		t.Fatalf("invalid native storage snapshot: %+v", host.Host)
	}
	details := host.Host
	if device := details.Storage.Devices[disk]; device == nil || len(device.Partitions) == 0 || device.SizeBytes <= 0 {
		t.Fatalf("root disk or its partitions missing: %+v", details.Storage.Devices)
	}
	if root := details.Storage.Mounts["root"]; root.State != "mounted" || root.Device == "" ||
		details.Filesystems["root"] == nil || details.Filesystems["root"].TotalBytes <= 0 || details.Storage.Mounts["missing"].State != "absent" {
		t.Fatalf("unexpected mounts: %+v", details.Storage.Mounts)
	}
	body, err := json.Marshal(details)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, body, 0600); err != nil {
		t.Fatal(err)
	}
}
