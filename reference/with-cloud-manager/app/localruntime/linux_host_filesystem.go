package localruntime

import (
	"context"
	"strings"
)

type linuxMountBinding struct {
	id, number, root, filesystem, source string
	readOnly                             bool
	protected                            bool
}

var mountUnescape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

func mountBindings(body []byte, targets []linuxMount) map[string]linuxMountBinding {
	result := make(map[string]linuxMountBinding, len(targets))
	paths := make(map[string]struct{}, len(targets))
	for _, mount := range targets {
		paths[mount.Path] = struct{}{}
	}
	for line := range strings.SplitSeq(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 7 {
			continue
		}
		path := mountUnescape.Replace(fields[4])
		if _, ok := paths[path]; !ok {
			continue
		}
		if _, exists := result[path]; exists {
			// 同一路径有叠加挂载时，无法仅从路径判断采样对应的挂载。
			result[path] = linuxMountBinding{}
			continue
		}
		separator := -1
		for i := 6; i < len(fields)-3; i++ {
			if fields[i] == "-" {
				separator = i
				break
			}
		}
		if separator == -1 || !validDeviceNumber(fields[2]) || !validLabel.MatchString(fields[separator+1]) {
			result[path] = linuxMountBinding{}
			continue
		}
		result[path] = linuxMountBinding{id: fields[0], number: fields[2], root: fields[3],
			filesystem: fields[separator+1], source: fields[separator+2],
			readOnly:  hasMountFlag(fields[5], "ro") || hasMountFlag(fields[separator+3], "ro"),
			protected: hasMountFlag(fields[5], "nodev") && hasMountFlag(fields[5], "nosuid") && hasMountFlag(fields[5], "noexec")}
	}
	return result
}

func hasMountFlag(options, flag string) bool {
	for option := range strings.SplitSeq(options, ",") {
		if option == flag {
			return true
		}
	}
	return false
}

func readHostFilesystems(ctx context.Context, targets []linuxMount, devices map[string]*HostBlockDevice) (map[string]*HostFilesystem, map[string]HostMount) {
	result := make(map[string]*HostFilesystem, len(targets))
	mounts := make(map[string]HostMount, len(targets))
	if len(targets) == 0 {
		return result, mounts
	}
	const mountinfo = "/proc/self/mountinfo"
	beforeBytes := readHostFile(mountinfo, 512<<10)
	before := mountBindings(beforeBytes, targets)
	for _, mount := range targets {
		result[mount.Name] = nil
		if ctx.Err() == nil && before[mount.Path].id != "" {
			result[mount.Name] = hostFilesystemProbe(mount.Path)
		}
	}
	afterBytes := readHostFile(mountinfo, 512<<10)
	after := mountBindings(afterBytes, targets)
	deviceByNumber := blockDeviceNames(devices)
	for _, mount := range targets {
		old, beforeFound := before[mount.Path]
		current, afterFound := after[mount.Path]
		switch {
		case len(beforeBytes) == 0 || len(afterBytes) == 0 || beforeFound != afterFound || old != current || ctx.Err() != nil:
			mounts[mount.Name] = HostMount{State: "unavailable"}
			result[mount.Name] = nil
		case !beforeFound:
			mounts[mount.Name] = HostMount{State: "absent"}
		case old.id == "":
			mounts[mount.Name] = HostMount{State: "unavailable"}
		default:
			ro := old.readOnly
			mounts[mount.Name] = HostMount{State: "mounted", Filesystem: old.filesystem,
				Number: old.number, Device: deviceByNumber[old.number], ReadOnly: &ro}
		}
	}
	return result, mounts
}

func blockDeviceNames(devices map[string]*HostBlockDevice) map[string]string {
	names := make(map[string]string)
	add := func(number, name string) {
		if known, found := names[number]; found && known != name {
			names[number] = ""
		} else {
			names[number] = name
		}
	}
	for name, device := range devices {
		if device == nil {
			continue
		}
		add(device.Number, name)
		for _, part := range device.Partitions {
			add(part.Number, part.Name)
		}
	}
	return names
}
