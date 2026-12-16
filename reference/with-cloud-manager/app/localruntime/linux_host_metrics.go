package localruntime

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"with-cloud-manager/internal/provider/redfish"
)

type linuxMount struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type linuxHostSource struct {
	Name                string               `json:"name"`
	SystemUUID          string               `json:"system_uuid"`
	Disks               []string             `json:"disks,omitempty"`
	Interfaces          []string             `json:"interfaces,omitempty"`
	Filesystems         []linuxMount         `json:"filesystems,omitempty"`
	Services            []string             `json:"services,omitempty"`
	Processes           []string             `json:"processes,omitempty"`
	TerminableProcesses []terminableProcess  `json:"terminable_processes,omitempty"`
	ManagedVolumeGroups []managedVolumeGroup `json:"managed_volume_groups,omitempty"`
	ManagedMounts       []managedHostMount   `json:"managed_mounts,omitempty"`
	Systemctl           string               `json:"systemctl,omitempty"`
}

func (s linuxHostSource) valid() bool {
	if !validLabel.MatchString(s.Name) || !redfish.ValidUUID(s.SystemUUID) || s.SystemUUID != strings.ToLower(s.SystemUUID) ||
		s.SystemUUID == "ffffffff-ffff-ffff-ffff-ffffffffffff" || (len(s.Disks) != 0 && !validNames(s.Disks, maxHostTargets)) ||
		(len(s.Interfaces) != 0 && !validNames(s.Interfaces, maxHostTargets)) || len(s.Filesystems) > maxHostTargets || len(s.Services) > maxHostTargets ||
		(s.Systemctl != "" && !cleanAbsolute(s.Systemctl)) || !validHostProcessNames(s.Processes) ||
		!s.validTerminations() || !s.validManagedMounts() || !s.validVolumeGroups() {
		return false
	}
	services := make(map[string]struct{}, len(s.Services))
	for _, unit := range s.Services {
		if _, seen := services[unit]; seen || !hostServiceName.MatchString(unit) {
			return false
		}
		services[unit] = struct{}{}
	}
	mounts := make(map[string]struct{}, len(s.Filesystems))
	for _, mount := range s.Filesystems {
		if _, seen := mounts[mount.Name]; seen || !validLabel.MatchString(mount.Name) || len(mount.Path) > 1024 || (mount.Path != "/" && !cleanAbsolute(mount.Path)) {
			return false
		}
		mounts[mount.Name] = struct{}{}
	}
	return true
}

func readLinuxHost(ctx context.Context, source linuxHostSource) (Resource, error) {
	card, err := linuxHardwareIdentity()
	if err != nil || card != source.SystemUUID {
		return Resource{}, errObservation
	}
	var before, after linuxHostCounters
	var previousProcesses, currentProcesses processCounters
	processes := make(map[string]struct{}, len(source.Processes))
	for _, name := range source.Processes {
		processes[name] = struct{}{}
	}
	var frequency uint64
	if len(processes) != 0 {
		frequency = processClockTicks(readHostFile("/proc/self/auxv", 4096))
	}
	sample, usage, err := sampleProcUsage(ctx, func(ctx context.Context) ([]byte, error) {
		raw, err := readLinuxProc(ctx)
		if err == nil {
			before, after = after, readHostCounters(source)
			if len(processes) != 0 {
				previousProcesses, currentProcesses = currentProcesses, scanLinuxProcesses(ctx, processes)
			}
		}
		return raw, err
	}, "linux-host", "linux-proc")
	if err != nil {
		return Resource{}, err
	}
	load := readHostFile("/proc/loadavg", 256)
	devices := readHostBlockDevices(ctx, source.Disks, "/sys/class/block")
	filesystems, mounts := readHostFilesystems(ctx, source.Filesystems, devices)
	services, restarts := readHostServices(ctx, source)
	details := &HostDetails{
		Load: readHostLoad(load), Tasks: readHostTasks(load), Pressure: readHostPressure(),
		Swap:  readHostSwap(readHostFile("/proc/meminfo", 128<<10)),
		Disks: diskRates(source.Disks, before, after), Interfaces: interfaceRates(source.Interfaces, before, after),
		Filesystems: filesystems, Services: services, ServiceRestarts: restarts,
	}
	if len(source.Disks)+len(source.Filesystems)+len(source.ManagedVolumeGroups) != 0 {
		details.Storage = &HostStorage{Devices: devices, Mounts: mounts}
		publishHostMountPlans(ctx, source, details.Storage)
		publishHostVolumeGroupPlans(ctx, source, details.Storage)
	}
	if len(processes) != 0 {
		details.Processes = summarizeProcesses(previousProcesses, currentProcesses, frequency)
		publishProcessTerminationPlans(ctx, source, details.Processes)
	}
	current, err := linuxHardwareIdentity()
	if err != nil || current != card {
		return Resource{}, errObservation
	}
	return Resource{Kind: "linux-host", ID: "linux-host:" + card, Name: source.Name, State: "running",
		Runtime: "linux", CPU: sample.cores, MemoryBytes: sample.memTotal, Utilization: usage, Host: details}, nil
}

func linuxHardwareIdentity() (string, error) {
	f, err := os.Open("/sys/class/dmi/id/product_uuid")
	if err != nil {
		return "", errObservation
	}
	body, err := io.ReadAll(io.LimitReader(f, 80))
	err = errors.Join(err, f.Close())
	if err != nil || len(body) == 80 {
		return "", errObservation
	}
	return strings.ToLower(strings.TrimSpace(string(body))), nil
}

func readLinuxProc(ctx context.Context) ([]byte, error) {
	var out bytes.Buffer
	for _, path := range []string{"/proc/uptime", "/proc/stat", "/proc/meminfo"} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file, err := os.Open(path)
		if err != nil {
			return nil, errObservation
		}
		if err := errors.Join(appendProcFile(&out, file), file.Close()); err != nil {
			return nil, errObservation
		}
	}
	return out.Bytes(), nil
}

func readHostFile(path string, limit int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	err = errors.Join(err, f.Close())
	if err != nil || int64(len(body)) > limit {
		return nil
	}
	return body
}

type linuxHostCounters struct {
	at         time.Time
	disks      map[string]diskCounters
	interfaces map[string]interfaceCounters
}
