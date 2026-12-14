package localruntime

import (
	"strings"

	"with-cloud-manager/internal/provider/redfish"
)

const (
	hostMountKind   = "site-mount"
	volumeMounted   = "volume_mounted"
	volumeUnmounted = "volume_unmounted"
	mountNotSent    = "mount_not_dispatched"
	mountReadOnly   = `{"read_only":true}`
	mountReadWrite  = `{"read_only":false}`
)

type managedHostMount struct {
	Name     string `json:"name"`
	Device   string `json:"device"`
	UUID     string `json:"uuid"`
	ReadOnly bool   `json:"read_only"`
	path     string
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
			!strings.HasPrefix(profile.path, "/mnt/") || !cleanAbsolute(profile.path) {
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
	return found && redfish.ValidUUID(uuid) && uuid == strings.ToLower(uuid) && p.Version == "ext4" &&
		(p.Action == "mount" || p.Action == "unmount") && validDeviceNumber(p.Source) &&
		validSHA(p.Generation) && validSHA(p.ArtifactSHA256) && validSHA(p.BaselineSHA256) &&
		(p.Manifest == mountReadOnly || p.Manifest == mountReadWrite) &&
		p.SHA256 == p.mountFingerprint() && p.Origin == "" && p.Size == 0
}

func (m HostMount) validPlan(name string) bool {
	p := m.Plan
	return p == nil || p.Kind == hostMountKind && p.valid() && p.Target == name &&
		(p.Action == "mount" && m.State == "absent" ||
			p.Action == "unmount" && m.State == "mounted" && p.Source == m.Number && p.Version == m.Filesystem &&
				m.ReadOnly != nil && *m.ReadOnly == (p.Manifest == mountReadOnly))
}
