package delivery

import "strings"

type ProjectReleaseDescriptor struct {
	Name               string                `json:"name"`
	Version            string                `json:"version"`
	Generation         string                `json:"generation"`
	Runtime            string                `json:"runtime"`
	HostSHA256         string                `json:"host_sha256"`
	ArtifactSHA256     string                `json:"artifact_sha256"`
	FragmentSHA256     string                `json:"fragment_sha256"`
	MemoryMiB          int                   `json:"memory_mib"`
	CPUMilli           int                   `json:"cpu_milli"`
	ReadinessProbe     bool                  `json:"readiness_probe"`
	VersionedReadiness bool                  `json:"versioned_readiness,omitempty"`
	StopTimeoutSeconds int                   `json:"stop_timeout_seconds,omitempty"`
	EditableLimits     ProjectResourceLimits `json:"editable_limits,omitzero"`
}

type ProjectReleasePreview struct {
	Intent           ProjectReleaseIntent
	Candidate        ProjectReleaseDescriptor
	PreviousState    string
	PreviousStartup  string
	PreviousFragment string
}

func (d ProjectReleaseDescriptor) Valid() bool {
	return ValidNativeProjectName(d.Name) && versionPattern.MatchString(d.Version) &&
		hexDigestPattern.MatchString(d.Generation) && hexDigestPattern.MatchString(d.HostSHA256) &&
		hexDigestPattern.MatchString(d.ArtifactSHA256) && hexDigestPattern.MatchString(d.FragmentSHA256) &&
		(d.Runtime == "generic" || managedProjectRuntimeKind(d.Runtime)) &&
		(!d.VersionedReadiness || d.ReadinessProbe) && validProjectStopTimeout(d.StopTimeoutSeconds) &&
		(ProjectResourceLimits{MemoryMiB: d.MemoryMiB, CPUMilli: d.CPUMilli}).Valid() &&
		(d.EditableLimits == (ProjectResourceLimits{}) || d.EditableLimits.Allows(ProjectResourceLimits{MemoryMiB: d.MemoryMiB, CPUMilli: d.CPUMilli}))
}

func DescribeProjectRelease(path string) (ProjectReleaseDescriptor, error) {
	n, err := inspectProjectCandidate(path)
	if err != nil {
		return ProjectReleaseDescriptor{}, err
	}
	return n.descriptor(), nil
}

func inspectProjectCandidate(path string) (nativeRelease, error) {
	return loadProjectReleaseCandidate(path, ProjectResourceLimits{}, func(project NativeProject) (ProjectUnit, error) {
		return composeProjectUnit(project, func(path, digest string, _ bool) error {
			if !safeAbsolute(path) || !hexDigestPattern.MatchString(digest) {
				return errProjectRelease
			}
			return nil
		})
	})
}

func (n nativeRelease) descriptor() ProjectReleaseDescriptor {
	return ProjectReleaseDescriptor{Name: n.Name, Version: n.Version, Runtime: n.language, HostSHA256: n.HostSHA256,
		Generation:     sum([]byte(strings.Join([]string{"project-release-console", n.boot, n.artifact}, "\x00"))),
		ArtifactSHA256: n.artifact, FragmentSHA256: n.unit.SHA256, MemoryMiB: n.memory, CPUMilli: n.cpu,
		ReadinessProbe: n.ReadinessURL != "", VersionedReadiness: n.VersionedReadiness, StopTimeoutSeconds: n.stopTimeoutSeconds, EditableLimits: n.editableLimits}
}
