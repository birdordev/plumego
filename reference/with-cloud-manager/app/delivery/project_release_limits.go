package delivery

import (
	"encoding/json"
	"errors"
	"os"
)

type ProjectResourceLimits struct {
	MemoryMiB int `json:"memory_mib"`
	CPUMilli  int `json:"cpu_milli"`
}

func (l ProjectResourceLimits) Valid() bool {
	return l.MemoryMiB >= 16 && l.MemoryMiB <= 1048576 && l.CPUMilli >= 100 && l.CPUMilli <= 128000
}

func (l ProjectResourceLimits) Allows(candidate ProjectResourceLimits) bool {
	return l.Valid() && candidate.Valid() && candidate.MemoryMiB <= l.MemoryMiB && candidate.CPUMilli <= l.CPUMilli
}

type projectLimitPin struct {
	SourceSHA256 string                `json:"source_sha256"`
	Limits       ProjectResourceLimits `json:"limits"`
}

func (n nativeRelease) limitPinName() string {
	return "project-limits-" + sum([]byte(n.Name+"\x00"+n.Version)) + ".json"
}

func (n *nativeRelease) resolveLimits(project *NativeProject, requested ProjectResourceLimits) (retErr error) {
	if n.WebLimits == (ProjectResourceLimits{}) {
		if requested != (ProjectResourceLimits{}) {
			return ErrProjectReleaseIneligible
		}
		return nil
	}
	defaults := ProjectResourceLimits{MemoryMiB: project.MemoryMiB, CPUMilli: project.CPUMilli}
	if !n.WebLimits.Allows(defaults) || requested != (ProjectResourceLimits{}) && !n.WebLimits.Allows(requested) {
		return ErrProjectReleaseIneligible
	}
	source, err := json.Marshal(struct {
		Profile ProjectReleaseProfile
		Project NativeProject
	}{n.ProjectReleaseProfile, *project})
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(n.Journal)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	desired := defaults
	if requested != (ProjectResourceLimits{}) {
		desired = requested
	}
	pin := projectLimitPin{SourceSHA256: sum(source), Limits: desired}
	raw, err := readSiteDestination(root, n.limitPinName())
	switch {
	case errors.Is(err, os.ErrNotExist):
		n.editableLimits = n.WebLimits
	case err != nil:
		return err
	default:
		var recorded projectLimitPin
		if err := decodeSiteJSON(raw, &recorded); err != nil || recorded.SourceSHA256 != pin.SourceSHA256 ||
			!n.WebLimits.Allows(recorded.Limits) || requested != (ProjectResourceLimits{}) && recorded.Limits != requested {
			return errors.Join(ErrProjectReleaseIneligible, err)
		}
		pin = recorded
	}
	n.limitPin = &pin
	n.requestedLimits = requested
	project.MemoryMiB, project.CPUMilli = pin.Limits.MemoryMiB, pin.Limits.CPUMilli
	return nil
}

func (n nativeRelease) pinReleaseLimits(root *os.Root) error {
	if n.limitPin == nil {
		return nil
	}
	raw, err := readSiteDestination(root, n.limitPinName())
	if err == nil {
		var recorded projectLimitPin
		if err := decodeSiteJSON(raw, &recorded); err != nil || recorded != *n.limitPin {
			return errors.Join(ErrProjectReleaseIneligible, err)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	body, err := json.Marshal(n.limitPin)
	if err != nil {
		return err
	}
	return publishSiteContent(root, n.limitPinName(), body)
}
