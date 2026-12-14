package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/app/delivery"
)

const podmanResourceKind = "site-podman-resource"
const podmanOwnerLabel = "io.plumego.podman.owner"
const podmanOperationLabel = "io.plumego.podman.operation"

type PodmanResourceProfile struct {
	Name                string                       `json:"name"`
	Socket              string                       `json:"socket"`
	EngineID            string                       `json:"engine_id"`
	Images              map[string]string            `json:"images,omitempty"`
	Networks            map[string]PodmanNetworkSpec `json:"networks,omitempty"`
	Volumes             map[string]string            `json:"volumes,omitempty"`
	RegistryCredentials map[string]string            `json:"registry_credentials,omitempty"`
	RegistryRefs        []string                     `json:"registry_refs,omitempty"`
}

type PodmanNetworkSpec struct {
	Name     string `json:"name"`
	Internal bool   `json:"internal"`
}

type resourceEngine struct {
	PodmanResourceProfile
	runtime string
	client  *http.Client
	close   func()
}

type engineResourceTarget struct {
	kind, name, logical string
	registry            string
	internal            bool
}

type engineResourceState struct {
	identity  string
	operation string
	size      int64
	attached  bool
}

func (cfg collectorConfig) readResourceProfile(path, runtime string) (PodmanResourceProfile, error) {
	var p PodmanResourceProfile
	if err := delivery.DecodeFile(path, &p); err != nil {
		return PodmanResourceProfile{}, errors.Join(ErrInvalid, err)
	}
	bindings, err := cfg.RegistryProfiles.resolve(p.RegistryRefs, p.RegistryCredentials)
	if err != nil {
		return PodmanResourceProfile{}, err
	}
	p.RegistryCredentials = bindings
	if !p.valid(runtime) {
		return PodmanResourceProfile{}, ErrInvalid
	}
	return p, nil
}

func (cfg collectorConfig) openResourceEngine(path, runtime string) (resourceEngine, error) {
	p, err := cfg.readResourceProfile(path, runtime)
	if err != nil {
		return resourceEngine{}, err
	}
	return p.connect(runtime)
}

func (p PodmanResourceProfile) connect(runtime string) (resourceEngine, error) {
	client, close, err := localDockerClient(p.Socket)
	if err != nil {
		return resourceEngine{}, err
	}
	return resourceEngine{p, runtime, client, close}, nil
}

func (p PodmanResourceProfile) valid(runtime string) bool {
	total := len(p.Images) + len(p.Networks) + len(p.Volumes)
	engineOK := runtime == "docker" && validAssetID.MatchString(p.EngineID) || runtime == "podman" && validSHA(p.EngineID)
	if !validPodmanProfileName(p.Name) || !engineOK ||
		!cleanAbsolute(p.Socket) || total < 1 || total > 32 {
		return false
	}
	images, networks, volumes := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for logical, image := range p.Images {
		if !validLabel.MatchString(logical) || !validPinnedResourceImage(image) || images[image] {
			return false
		}
		images[image] = true
	}
	for logical, network := range p.Networks {
		if !validLabel.MatchString(logical) || !validLabel.MatchString(network.Name) || networks[network.Name] {
			return false
		}
		networks[network.Name] = true
	}
	for logical, volume := range p.Volumes {
		if !validLabel.MatchString(logical) || !validLabel.MatchString(volume) || volumes[volume] {
			return false
		}
		volumes[volume] = true
	}
	return p.validRegistryCredentials()
}

func validPinnedResourceImage(ref string) bool {
	name, digest, ok := strings.Cut(ref, "@sha256:")
	return ok && len(name) < 192 && validAssetID.MatchString(name) && strings.Count(name, "/") >= 1 &&
		strings.ToLower(name) == name && validSHA(digest)
}

func engineResourceAction(action string) (string, bool) {
	switch action {
	case "pull-image":
		return "image", true
	case "create-network":
		return "network", true
	case "create-volume":
		return "volume", true
	case "remove-image":
		return "image", false
	case "remove-network":
		return "network", false
	case "remove-volume":
		return "volume", false
	default:
		return "", false
	}
}

func (p resourceEngine) target(kind, resource string) engineResourceTarget {
	t := engineResourceTarget{kind: kind, logical: resource}
	switch kind {
	case "image":
		t.name = p.Images[resource]
		if authority := registryAuthority(t.name); p.RegistryCredentials[authority] != "" {
			t.registry = authority
		}
	case "network":
		network := p.Networks[resource]
		t.name, t.internal = network.Name, network.Internal
	case "volume":
		t.name = p.Volumes[resource]
	}
	return t
}

func (p resourceEngine) verifyEngine(ctx context.Context) error {
	identity, err := runtimeIdentity(ctx, p.client, p.runtime)
	if err != nil {
		return err
	}
	if identity != p.EngineID {
		return ErrConflict
	}
	return nil
}

func (p PodmanResourceProfile) generation() (string, error) {
	binding, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return digest(binding), nil
}

func (p resourceEngine) plan(action string, target engineResourceTarget, identity string) (OperationPlan, error) {
	artifact, err := p.generation()
	if err != nil {
		return OperationPlan{}, err
	}
	if p.runtime == "docker" {
		return engineResourcePlan(dockerResourceKind, p.Name, artifact, action, target, identity)
	}
	if action == "pull-image" && target.registry != "" {
		return engineResourcePlan(podmanResourceKind, p.Name, artifact, action, target, identity)
	}
	baseline := digest([]byte("plumego.podman.resource.state.v1\x00" + identity))
	return OperationPlan{Kind: podmanResourceKind, Target: p.Name, Action: action, Resource: target.logical,
		ArtifactSHA256: artifact, BaselineSHA256: baseline,
		SHA256: podmanResourceFingerprint(artifact, baseline, action, target.logical)}, nil
}

func podmanResourceFingerprint(artifact, baseline, action, resource string) string {
	return digest([]byte(strings.Join([]string{podmanResourceKind, artifact, baseline, action, resource}, "\x00")))
}

func PlanPodmanResource(ctx context.Context, profile, action, resource string) (OperationPlan, error) {
	p, err := (collectorConfig{}).openResourceEngine(profile, "podman")
	if err != nil {
		return OperationPlan{}, err
	}
	defer p.close()
	plan, err := p.preflight(ctx, action, resource)
	if err != nil {
		return OperationPlan{}, errors.Join(ErrConflict, err)
	}
	return plan, nil
}

func (p resourceEngine) preflight(ctx context.Context, action, resource string) (OperationPlan, error) {
	kind, creating := engineResourceAction(action)
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	target := p.target(kind, resource)
	if target.name == "" {
		return OperationPlan{}, ErrConflict
	}
	if err := p.verifyEngine(ctx); err != nil {
		return OperationPlan{}, err
	}
	state, err := p.observe(ctx, target)
	if err != nil {
		return OperationPlan{}, err
	}
	if creating == (state.identity != "") || state.attached {
		return OperationPlan{}, ErrConflict
	}
	if action == "pull-image" {
		if _, err := p.readRegistryCredential(target); err != nil {
			return OperationPlan{}, err
		}
	}
	if err := p.verifyEngine(ctx); err != nil {
		return OperationPlan{}, err
	}
	return p.plan(action, target, state.identity)
}

func InspectPodmanResources(ctx context.Context, profile string) ([]Resource, error) {
	p, err := (collectorConfig{}).openResourceEngine(profile, "podman")
	if err != nil {
		return nil, err
	}
	defer p.close()
	return p.inventory(ctx), nil
}

func (p resourceEngine) inventory(ctx context.Context) []Resource {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	engineKind := p.runtime + "-engine"
	engine := Resource{ID: engineKind + ":" + p.Name, Kind: engineKind, Name: p.Name, State: "running", Runtime: p.runtime}
	items := []Resource{engine}
	if err := p.verifyEngine(ctx); err != nil {
		items[0].State = "degraded"
		return items
	}
	targets := make([]engineResourceTarget, 0, len(p.Images)+len(p.Networks)+len(p.Volumes))
	for logical := range p.Images {
		targets = append(targets, p.target("image", logical))
	}
	for logical := range p.Networks {
		targets = append(targets, p.target("network", logical))
	}
	for logical := range p.Volumes {
		targets = append(targets, p.target("volume", logical))
	}
	for _, target := range targets {
		state, err := p.readResource(ctx, target)
		kind := p.runtime + "-" + target.kind
		if err == nil && state.identity != "" {
			items = append(items, Resource{ID: kind + ":" + p.Name + ":" + target.logical, Parent: engine.ID,
				Kind: kind, Runtime: p.runtime, Name: target.logical, State: "running", DiskBytes: state.size})
		} else if err != nil {
			items[0].State = "degraded"
		}
	}
	if err := p.verifyEngine(ctx); err != nil {
		items[0].State = "degraded"
		return items[:1]
	}
	slices.SortFunc(items[1:], func(a, b Resource) int { return strings.Compare(a.ID, b.ID) })
	return items
}
