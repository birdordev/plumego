package localruntime

import (
	"encoding/json"
	"strings"
)

const dockerResourceKind = "site-docker-resource"

type engineResourceBaseline struct {
	Reference string `json:"reference"`
	Identity  string `json:"identity,omitempty"`
	Internal  bool   `json:"internal,omitempty"`
	Registry  string `json:"registry,omitempty"`
}

func (p OperationPlan) engineResourceCatalogBound() bool {
	return p.Kind == dockerResourceKind || p.Kind == podmanResourceKind && p.Manifest != ""
}

func engineResourcePlan(kind, profile, generation, action string, target engineResourceTarget, identity string) (OperationPlan, error) {
	state := engineResourceBaseline{Reference: target.name, Identity: identity, Internal: target.internal}
	if action == "pull-image" {
		state.Registry = target.registry
	}
	summary, err := json.Marshal(state)
	if err != nil {
		return OperationPlan{}, err
	}
	p := OperationPlan{Kind: kind, Target: profile, Action: action, Resource: target.logical,
		ArtifactSHA256: generation, BaselineSHA256: digest(summary), Manifest: string(summary)}
	p.SHA256 = digest([]byte(strings.Join([]string{p.Kind, p.Target, p.ArtifactSHA256, p.BaselineSHA256, p.Action, p.Resource}, "\x00")))
	return p, nil
}

func (p OperationPlan) engineResourceBaseline() (engineResourceBaseline, bool) {
	var state engineResourceBaseline
	kind, creating := engineResourceAction(p.Action)
	if kind == "" || len(p.Manifest) > 512 || digest([]byte(p.Manifest)) != p.BaselineSHA256 ||
		json.Unmarshal([]byte(p.Manifest), &state) != nil || state.Internal && kind != "network" ||
		p.Kind == podmanResourceKind && state.Registry == "" ||
		state.Registry != "" && (p.Action != "pull-image" || registryAuthority(state.Reference) != state.Registry) ||
		creating && state.Identity != "" || !creating && !validSHA(state.Identity) {
		return state, false
	}
	target := engineResourceTarget{kind: kind, name: state.Reference, logical: p.Resource, internal: state.Internal, registry: state.Registry}
	bound, err := engineResourcePlan(p.Kind, p.Target, p.ArtifactSHA256, p.Action, target, state.Identity)
	referenceOK := kind == "image" && validPinnedResourceImage(state.Reference) || kind != "image" && validLabel.MatchString(state.Reference)
	return state, referenceOK && err == nil && bound == p
}

func canonicalDockerDigest(reference string) string {
	name, digest, ok := strings.Cut(reference, "@")
	if !ok {
		return reference
	}
	domain, repo, nested := strings.Cut(name, "/")
	switch {
	case !nested:
		repo = name
	case domain == "docker.io" || domain == "index.docker.io":
	case domain == "localhost" || strings.ContainsAny(domain, ".:"):
		return reference
	default:
		repo = name
	}
	if !strings.Contains(repo, "/") {
		repo = "library/" + repo
	}
	return "docker.io/" + repo + "@" + digest
}
