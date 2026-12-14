package localruntime

import (
	"errors"
	"maps"
	"slices"
)

const maxRegistryProfiles = 16

type registryProfiles map[string]registryProfile

type registryProfile struct {
	Registry       string `json:"registry"`
	CredentialFile string `json:"credential_file"`
}

func (p registryProfiles) valid() bool {
	if len(p) > maxRegistryProfiles {
		return false
	}
	for name, profile := range p {
		if !validPodmanProfileName(name) || profile.Registry == "" ||
			registryAuthority(profile.Registry+"/image") != profile.Registry || !cleanAbsolute(profile.CredentialFile) {
			return false
		}
	}
	return true
}

func (p registryProfiles) resolve(refs []string, direct map[string]string) (map[string]string, error) {
	if len(refs) == 0 {
		return direct, nil
	}
	if len(refs) > maxRegistryProfiles {
		return nil, ErrInvalid
	}
	bindings := make(map[string]string, len(refs)+len(direct))
	maps.Copy(bindings, direct)
	bound := make(map[string]bool, len(refs)+len(direct))
	for authority := range direct {
		bound[canonicalRegistryAuthority(authority)] = true
	}
	for _, name := range refs {
		profile, exists := p[name]
		if !exists {
			return nil, errors.Join(ErrInvalid, errRegistryCredential)
		}
		authority := canonicalRegistryAuthority(profile.Registry)
		if bound[authority] {
			return nil, errors.Join(ErrConflict, errRegistryCredential)
		}
		bound[authority] = true
		bindings[profile.Registry] = profile.CredentialFile
	}
	return bindings, nil
}

func canonicalRegistryAuthority(authority string) string {
	if authority == "index.docker.io" {
		return "docker.io"
	}
	return authority
}

func (p registryProfiles) observation(users map[string][]RegistryConsumer) []Resource {
	items := make([]Resource, 0, len(p))
	for name, profile := range p {
		state := "running"
		if _, err := readRegistryCredential(profile.Registry, profile.CredentialFile); err != nil {
			state = "degraded"
		}
		consumers := slices.Clone(users[name])
		slices.SortFunc(consumers, compareRegistryConsumer)
		items = append(items, Resource{ID: registryProfileKind + ":" + name, Kind: registryProfileKind, Name: name, State: state,
			Registry: &RegistryObservation{Authority: profile.Registry, Consumers: slices.Compact(consumers)}})
	}
	return items
}
