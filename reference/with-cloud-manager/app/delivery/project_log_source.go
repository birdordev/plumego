package delivery

import (
	"context"
	"errors"
	"strings"
)

type ProjectLogSource struct {
	Unit       string
	Invocation string
}

func (n nativeRelease) projectLogRevision(invocation string) string {
	if !machineIDPattern.MatchString(invocation) || strings.Trim(invocation, "0") == "" {
		return ""
	}
	return sum([]byte(strings.Join([]string{n.boot, n.unit.Name, n.unit.SHA256, invocation}, "\x00")))
}

func ResolveProjectLogSource(ctx context.Context, profile, revision string) (ProjectLogSource, error) {
	if !hexDigestPattern.MatchString(revision) {
		return ProjectLogSource{}, errProjectRelease
	}
	n, err := inspectProjectCandidate(profile)
	if err != nil {
		return ProjectLogSource{}, err
	}
	state, err := n.service(n.unit.SHA256).state(ctx)
	if err != nil || n.projectLogRevision(state.Invocation) != revision {
		return ProjectLogSource{}, errors.Join(errProjectRelease, err)
	}
	return ProjectLogSource{Unit: n.unit.Name, Invocation: state.Invocation}, nil
}
