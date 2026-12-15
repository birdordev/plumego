package localruntime

import (
	"regexp"
	"strconv"
	"strings"
)

const maxHostPartitions = 32

var blockDeviceNumber = regexp.MustCompile(`^(0|[1-9][0-9]{0,9}):(0|[1-9][0-9]{0,9})$`)

type HostStorage struct {
	Devices      map[string]*HostBlockDevice `json:"devices"`
	VolumeGroups map[string]HostVolumeGroup  `json:"volume_groups,omitempty"`
	Mounts       map[string]HostMount        `json:"mounts"`
}

type HostBlockDevice struct {
	Number           string          `json:"number"`
	SizeBytes        int64           `json:"size_bytes"`
	ReadOnly         bool            `json:"read_only"`
	Removable        *bool           `json:"removable,omitempty"`
	LogicalBlockSize *int64          `json:"logical_block_size,omitempty"`
	Partition        bool            `json:"partition"`
	Partitions       []HostPartition `json:"partitions,omitempty"`
	Partial          bool            `json:"partial,omitempty"`
}

type HostPartition struct {
	Name      string `json:"name"`
	Number    string `json:"number"`
	SizeBytes int64  `json:"size_bytes"`
	ReadOnly  bool   `json:"read_only"`
}

type HostMount struct {
	State          string         `json:"state"`
	Filesystem     string         `json:"filesystem,omitempty"`
	Number         string         `json:"number,omitempty"`
	Device         string         `json:"device,omitempty"`
	ReadOnly       *bool          `json:"read_only,omitempty"`
	Plan           *OperationPlan `json:"plan,omitempty"`
	Boot           string         `json:"boot,omitempty"`
	BootPlan       *OperationPlan `json:"boot_plan,omitempty"`
	Growth         string         `json:"growth,omitempty"`
	GrowthPlan     *OperationPlan `json:"growth_plan,omitempty"`
	Membership     string         `json:"membership,omitempty"`
	MembershipPlan *OperationPlan `json:"membership_plan,omitempty"`
}

func validDeviceNumber(number string) bool {
	if !blockDeviceNumber.MatchString(number) {
		return false
	}
	major, minor, _ := strings.Cut(number, ":")
	_, majorErr := strconv.ParseUint(major, 10, 32)
	_, minorErr := strconv.ParseUint(minor, 10, 32)
	return majorErr == nil && minorErr == nil
}

func (h HostStorage) valid() bool {
	if h.Devices == nil || h.Mounts == nil || len(h.Devices) > maxHostTargets || len(h.Mounts) > maxHostTargets || len(h.VolumeGroups) > maxHostTargets {
		return false
	}
	for name, group := range h.VolumeGroups {
		if !validLabel.MatchString(name) || !group.valid(name) {
			return false
		}
	}
	devices := make(map[string]string)
	for name, disk := range h.Devices {
		if !validLabel.MatchString(name) || disk != nil && !disk.valid(name, devices) {
			return false
		}
	}
	for name, mount := range h.Mounts {
		if !validLabel.MatchString(name) || !mount.valid(devices) || !mount.validPlan(name) || !mount.validBootPlan(name) || !mount.validGrowthPlan(name) || !mount.validMembershipPlan(name) {
			return false
		}
	}
	return true
}

func (d HostBlockDevice) valid(name string, devices map[string]string) bool {
	if !validDeviceNumber(d.Number) || !hostValues(d.SizeBytes) || len(d.Partitions) > maxHostPartitions ||
		d.Partition && len(d.Partitions) != 0 || d.LogicalBlockSize != nil && (*d.LogicalBlockSize < 1 || *d.LogicalBlockSize > 1<<20) {
		return false
	}
	if number, seen := devices[name]; seen && number != d.Number {
		return false
	}
	devices[name] = d.Number
	partitions := make(map[string]struct{}, len(d.Partitions))
	for _, part := range d.Partitions {
		number, seen := devices[part.Name]
		_, duplicate := partitions[part.Name]
		if !validLabel.MatchString(part.Name) || !validDeviceNumber(part.Number) || !hostValues(part.SizeBytes) ||
			part.Name == name || duplicate || seen && part.Number != number {
			return false
		}
		devices[part.Name] = part.Number
		partitions[part.Name] = struct{}{}
	}
	return true
}

func (m HostMount) valid(devices map[string]string) bool {
	switch m.State {
	case "mounted":
		return validLabel.MatchString(m.Filesystem) && validDeviceNumber(m.Number) && m.ReadOnly != nil &&
			(m.Device == "" || devices[m.Device] == m.Number)
	case "absent", "unavailable":
		return m.Filesystem == "" && m.Number == "" && m.Device == "" && m.ReadOnly == nil
	default:
		return false
	}
}
