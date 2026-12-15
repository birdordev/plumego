package localruntime

import (
	"strings"

	"with-cloud-manager/internal/provider/redfish"
)

const (
	hostMountKind     = "site-mount"
	volumeMounted     = "volume_mounted"
	volumeUnmounted   = "volume_unmounted"
	mountNotSent      = "mount_not_dispatched"
	mountReadOnly     = `{"read_only":true}`
	enableMountBoot   = "enable-mount-at-boot"
	disableMountBoot  = "disable-mount-at-boot"
	mountBootEnabled  = "mount_boot_enabled"
	mountBootDisabled = "mount_boot_disabled"
	mountReadWrite    = `{"read_only":false}`
)

type managedHostMount struct {
	Name            string                  `json:"name"`
	Device          string                  `json:"device"`
	UUID            string                  `json:"uuid"`
	LogicalGrowth   *managedLogicalGrowth   `json:"logical_growth,omitempty"`
	PartitionGrowth *managedPartitionGrowth `json:"partition_growth,omitempty"`
	ManageGrowth    bool                    `json:"manage_growth,omitempty"`
	ManageBoot      bool                    `json:"manage_boot,omitempty"`
	ReadOnly        bool                    `json:"read_only"`
	path            string
}

func (s linuxHostSource) hostMountProfile(name string) (managedHostMount, bool) {
	for _, entry := range s.ManagedMounts {
		if entry.Name != name {
			continue
		}
		for _, target := range s.Filesystems {
			if target.Name == name {
				entry.path = target.Path
				return entry, true
			}
		}
	}
	return managedHostMount{}, false
}

func (s linuxHostSource) validManagedMounts() bool {
	if len(s.ManagedMounts) > maxHostTargets {
		return false
	}
	names := make(map[string]struct{}, len(s.ManagedMounts))
	paths := make(map[string]struct{}, len(s.ManagedMounts))
	uuids := make(map[string]struct{}, len(s.ManagedMounts))
	for _, entry := range s.ManagedMounts {
		profile, found := s.hostMountProfile(entry.Name)
		_, duplicateName := names[entry.Name]
		_, duplicatePath := paths[profile.path]
		_, duplicateVolume := uuids[entry.UUID]
		if !found || duplicateName || duplicatePath || duplicateVolume || !validLabel.MatchString(entry.Name) ||
			!redfish.ValidUUID(entry.UUID) || entry.UUID != strings.ToLower(entry.UUID) ||
			!strings.HasPrefix(entry.Device, "/dev/") || !cleanAbsolute(entry.Device) || len(entry.Device) > 512 ||
			!strings.HasPrefix(profile.path, "/mnt/") || !cleanAbsolute(profile.path) || entry.ManageBoot && !validBootMountPath(profile.path) ||
			entry.ManageGrowth && entry.ReadOnly || entry.PartitionGrowth != nil &&
			(entry.ReadOnly || !entry.PartitionGrowth.valid()) || entry.LogicalGrowth != nil &&
			(entry.ReadOnly || entry.PartitionGrowth != nil || !entry.LogicalGrowth.valid()) {
			return false
		}
		names[entry.Name], paths[profile.path], uuids[entry.UUID] = struct{}{}, struct{}{}, struct{}{}
	}
	return true
}

func (p OperationPlan) mountFingerprint() string {
	return digest([]byte(strings.Join([]string{hostMountKind, p.Resource, p.Target, p.Action, p.Source,
		p.Version, p.Generation, p.ArtifactSHA256, p.BaselineSHA256, p.Manifest}, "\x00")))
}

func (p OperationPlan) validHostMount() bool {
	uuid, found := strings.CutPrefix(p.Resource, "linux-host:")
	if !found || !redfish.ValidUUID(uuid) || uuid != strings.ToLower(uuid) ||
		!validSHA(p.Generation) || !validSHA(p.ArtifactSHA256) || !validSHA(p.BaselineSHA256) ||
		p.SHA256 != p.mountFingerprint() || p.Origin != "" || p.Size != 0 {
		return false
	}
	if p.Action == retireThinPool {
		_, valid := parseThinPoolRetireManifest(p.Manifest)
		return p.Version == "lvm2" && p.Source == "" && valid
	}
	if p.Action == createThinPool {
		_, valid := parseThinPoolCreateManifest(p.Manifest)
		return p.Version == "lvm2" && p.Source == "" && valid
	}
	if p.Action == growThinPool {
		_, valid := parseThinPoolGrowthManifest(p.Manifest)
		return p.Version == "lvm2" && p.Source == "" && valid
	}
	if p.Action == restoreThinCrossPool {
		intent, valid := parseCrossPoolRestoreManifest(p.Manifest)
		return p.Version == "lvm2" && p.Source == "" && valid && intent.SourceGroup != p.Target
	}
	if p.Action == retireThinSnapshot {
		_, valid := parseThinSnapshotRetireManifest(p.Manifest)
		return p.Version == "lvm2" && p.Source == "" && valid
	}
	if p.Action == createThinSnapshot || p.Action == restoreThinSnapshot {
		manifest, valid := parseThinSnapshotManifest(p.Manifest)
		return p.Version == "lvm2" && p.Source == "" && valid && p.Action == thinSnapshotAction(manifest.Restore)
	}
	if p.Action == createThinVolume {
		_, valid := parseThinVolumeManifest(p.Manifest)
		return p.Version == "lvm2" && p.Source == "" && valid
	}
	if isVolumeGroupAction(p.Action) {
		_, valid := parseVolumeGroupManifest(p.Manifest)
		return p.Version == "lvm2" && p.Source == "" && valid
	}
	return p.Version == "ext4" &&
		(p.Action == "mount" || p.Action == "unmount" || isMountBootAction(p.Action) || p.Action == growMount || p.Action == growLogicalVolume || p.Action == growPhysicalVolume || isPhysicalMembershipAction(p.Action) || isPartitionGrowthAction(p.Action)) && validDeviceNumber(p.Source) && p.validMountManifest()
}

func (m HostMount) validPlan(name string) bool {
	p := m.Plan
	return p == nil || p.Kind == hostMountKind && p.valid() && p.Target == name &&
		(p.Action == "mount" && m.State == "absent" ||
			p.Action == "unmount" && m.State == "mounted" && p.Source == m.Number && p.Version == m.Filesystem &&
				m.ReadOnly != nil && *m.ReadOnly == (p.Manifest == mountReadOnly))
}

func validBootMountPath(path string) bool {
	for component := range strings.SplitSeq(strings.TrimPrefix(path, "/"), "/") {
		if !validLabel.MatchString(component) {
			return false
		}
	}
	return len(path) <= 512
}

func isMountBootAction(action string) bool {
	return action == enableMountBoot || action == disableMountBoot
}

func (m HostMount) validBootPlan(name string) bool {
	switch m.Boot {
	case "", "unavailable":
		return m.BootPlan == nil
	case "disabled", "enabled":
		p := m.BootPlan
		return p != nil && p.Kind == hostMountKind && p.valid() && p.Target == name &&
			(p.Action == enableMountBoot && m.Boot == "disabled" || p.Action == disableMountBoot && m.Boot == "enabled")
	default:
		return false
	}
}
