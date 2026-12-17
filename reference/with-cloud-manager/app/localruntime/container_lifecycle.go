package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"strings"
	"time"

	"with-cloud-manager/app/delivery"
)

const containerLifecycleKind = "site-container-lifecycle"
const lifecycleOwnerLabel = "io.plumego.container.owner"
const lifecycleSpecLabel = "io.plumego.container.spec"
const lifecycleOperationLabel = "io.plumego.container.operation"

type ContainerLifecycleProfile struct {
	Name          string                  `json:"name"`
	Version       string                  `json:"version"`
	Runtime       string                  `json:"runtime"`
	Socket        string                  `json:"socket"`
	EngineID      string                  `json:"engine_id"`
	Container     string                  `json:"container_name"`
	ImageID       string                  `json:"image_id"`
	NetworkID     string                  `json:"network_id,omitempty"`
	Command       []string                `json:"command,omitempty"`
	Volumes       []ContainerVolumeMount  `json:"volumes,omitempty"`
	RestartPolicy ContainerRestartPolicy  `json:"restart_policy,omitzero"`
	Limits        ContainerResourceLimits `json:"limits,omitzero"`
}

type ContainerVolumeMount struct {
	Name        string `json:"name"`
	Destination string `json:"destination"`
	ReadOnly    bool   `json:"read_only"`
}

type containerLifecycleSummary struct {
	Runtime       string                  `json:"runtime"`
	ImageID       string                  `json:"image_id"`
	NetworkID     string                  `json:"network_id,omitempty"`
	Volumes       []ContainerVolumeMount  `json:"volumes,omitempty"`
	Dependencies  string                  `json:"dependencies_sha256"`
	ContainerID   string                  `json:"container_id,omitempty"`
	SourceStatus  string                  `json:"source_status,omitempty"`
	RestartPolicy ContainerRestartPolicy  `json:"restart_policy,omitzero"`
	Limits        ContainerResourceLimits `json:"limits,omitzero"`
}

type ContainerLifecycleEvidence struct {
	ContainerID string `json:"container_id"`
}

type ContainerLifecycleStatus struct {
	HierarchyLimits  *PodmanHierarchyLimits   `json:"hierarchy_limits,omitempty"`
	VerifiedLimits   *ContainerResourceLimits `json:"verified_limits,omitempty"`
	State            string                   `json:"state"`
	ManagedContainer *NativeContainerProfile  `json:"managed_container,omitempty"`
}

type containerLifecycle struct {
	ContainerLifecycleProfile
	client   *http.Client
	close    func()
	artifact string
}

func openContainerLifecycle(profile string) (containerLifecycle, error) {
	p, artifact, err := readContainerLifecycleProfile(profile)
	if err != nil {
		return containerLifecycle{}, err
	}
	client, closeClient, err := localDockerClient(p.Socket)
	if err != nil {
		return containerLifecycle{}, err
	}
	return containerLifecycle{p, client, closeClient, artifact}, nil
}

func readContainerLifecycleProfile(profile string) (ContainerLifecycleProfile, string, error) {
	var p ContainerLifecycleProfile
	if err := delivery.DecodeFile(profile, &p); err != nil {
		return ContainerLifecycleProfile{}, "", errors.Join(ErrInvalid, err)
	}
	if !validLabel.MatchString(p.Name) ||
		!validLabel.MatchString(p.Version) || !validLabel.MatchString(p.Container) || !cleanAbsolute(p.Socket) ||
		!validAssetID.MatchString(p.EngineID) || !validLifecycleResources(p.Runtime, p.ImageID, p.NetworkID, p.Volumes) ||
		!p.RestartPolicy.valid() || !p.Limits.validFor(p.Runtime) || len(p.Command) > 32 {
		return ContainerLifecycleProfile{}, "", ErrInvalid
	}
	for _, arg := range p.Command {
		if len(arg) > 512 || strings.ContainsAny(arg, "\x00\r\n") {
			return ContainerLifecycleProfile{}, "", ErrInvalid
		}
	}
	// 容器归属绑定引擎身份，套接字路径可随执行器配置迁移。
	bound := p
	bound.Socket = ""
	raw, err := json.Marshal(bound)
	if err != nil {
		return ContainerLifecycleProfile{}, "", err
	}
	return p, digest(raw), nil
}

func validLifecycleResources(runtime, image, network string, volumes []ContainerVolumeMount) bool {
	if (runtime != "docker" && runtime != "podman") || !strings.HasPrefix(image, "sha256:") ||
		!validSHA(strings.TrimPrefix(image, "sha256:")) || network != "" && !validSHA(network) || len(volumes) > 8 {
		return false
	}
	destinations := make(map[string]bool, len(volumes))
	for _, volume := range volumes {
		dest := volume.Destination
		if !validLabel.MatchString(volume.Name) || !path.IsAbs(dest) || dest == "/" ||
			path.Clean(dest) != dest || len(dest) > 150 || strings.ContainsAny(dest, "\x00\r\n") || destinations[dest] {
			return false
		}
		for prev := range destinations {
			if strings.HasPrefix(dest, prev+"/") || strings.HasPrefix(prev, dest+"/") {
				return false
			}
		}
		destinations[dest] = true
	}
	return true
}

func (p containerLifecycle) verifyEngine(ctx context.Context) error {
	engine, err := runtimeIdentity(ctx, p.client, p.Runtime)
	if err != nil {
		return err
	}
	if engine != p.EngineID {
		return ErrConflict
	}
	if p.Runtime == "docker" {
		return p.verifyResourceControllers(ctx)
	}
	return nil
}

func (p containerLifecycle) plan(action, dependencies string, state lifecycleContainerState, generation string) (OperationPlan, error) {
	summary := containerLifecycleSummary{
		Runtime: p.Runtime, ImageID: p.ImageID, NetworkID: p.NetworkID, Volumes: p.Volumes,
		Dependencies: dependencies, ContainerID: state.ID, RestartPolicy: p.RestartPolicy, Limits: p.Limits,
	}
	if _, control := containerAction(action); control {
		summary.SourceStatus = lifecycleControlStatus(state.Status)
	}
	raw, err := json.Marshal(summary)
	if err != nil {
		return OperationPlan{}, err
	}
	plan := OperationPlan{Kind: containerLifecycleKind, Target: p.Name, Version: p.Version, Action: action, Resource: p.Container,
		BaselineSHA256: state.baseline(dependencies), ArtifactSHA256: p.artifact, Manifest: string(raw), Generation: generation}
	plan.SHA256 = plan.containerLifecycleFingerprint()
	envelope, err := json.Marshal(OperationInput{ID: strings.Repeat("a", 128), Plan: plan})
	if err != nil || len(envelope) > localOperationBodyLimit {
		return OperationPlan{}, ErrInvalid
	}
	return plan, nil
}

func (p OperationPlan) containerLifecycleFingerprint() string {
	fields := []string{containerLifecycleKind, p.Target, p.Version, p.Action, p.Resource, p.ArtifactSHA256, p.BaselineSHA256, p.Manifest}
	if p.Generation != "" {
		fields = append(fields, p.Generation)
	}
	return digest([]byte(strings.Join(fields, "\x00")))
}

func (p OperationPlan) containerLifecycleSummary() (containerLifecycleSummary, bool) {
	var summary containerLifecycleSummary
	if len(p.Manifest) > 3300 || json.Unmarshal([]byte(p.Manifest), &summary) != nil ||
		!validLifecycleResources(summary.Runtime, summary.ImageID, summary.NetworkID, summary.Volumes) ||
		!validSHA(summary.Dependencies) || !summary.RestartPolicy.valid() || !summary.Limits.validFor(summary.Runtime) || !summary.supports(p.Action) {
		return summary, false
	}
	raw, err := json.Marshal(summary)
	return summary, err == nil && string(raw) == p.Manifest
}

func (s containerLifecycleSummary) supports(action string) bool {
	switch action {
	case "create":
		return s.ContainerID == "" && s.SourceStatus == ""
	case "retire":
		return validSHA(s.ContainerID) && s.SourceStatus == ""
	default:
		control, ok := containerAction(action)
		return ok && validSHA(s.ContainerID) && control.canStartFrom(s.SourceStatus)
	}
}

func PlanContainerLifecycle(ctx context.Context, profile, action string) (OperationPlan, error) {
	return planContainerLifecycle(ctx, profile, action, "")
}

func planContainerLifecycle(ctx context.Context, profile, action, generation string) (OperationPlan, error) {
	if !validContainerLifecycleAction(action) {
		return OperationPlan{}, ErrInvalid
	}
	p, err := openContainerLifecycle(profile)
	if err != nil {
		return OperationPlan{}, err
	}
	defer p.close()
	if generation != "" && p.artifact != generation {
		return OperationPlan{}, ErrConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	dependencies, state, err := p.preflight(ctx, action)
	if err != nil {
		return OperationPlan{}, err
	}
	fingerprint, err := dependencies.fingerprint()
	if err != nil {
		return OperationPlan{}, err
	}
	return p.plan(action, fingerprint, state, generation)
}

func InspectContainerLifecycle(ctx context.Context, profile string) (ContainerLifecycleStatus, error) {
	return inspectContainerLifecycle(ctx, profile, "")
}

func inspectContainerLifecycle(ctx context.Context, profile, generation string) (ContainerLifecycleStatus, error) {
	p, err := openContainerLifecycle(profile)
	if err != nil {
		return ContainerLifecycleStatus{}, err
	}
	defer p.close()
	if generation != "" && p.artifact != generation {
		return ContainerLifecycleStatus{}, ErrConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := p.verifyEngine(ctx); err != nil {
		return ContainerLifecycleStatus{}, err
	}
	dependencies, err := p.dependencies(ctx)
	if err != nil {
		return ContainerLifecycleStatus{}, err
	}
	state, err := p.inspect(ctx, p.Container, dependencies.NetworkName)
	if err != nil {
		return ContainerLifecycleStatus{}, err
	}
	if state.ID == "" {
		return ContainerLifecycleStatus{State: "absent"}, nil
	}
	var verified *ContainerResourceLimits
	var hierarchy *PodmanHierarchyLimits
	if p.Runtime == "podman" && p.Limits != (ContainerResourceLimits{}) && (state.Status == "running" || state.Status == "paused") {
		hierarchy = new(PodmanHierarchyLimits)
		if err := p.verifyLivePodmanLimits(ctx, state, dependencies.NetworkName, hierarchy); err != nil {
			return ContainerLifecycleStatus{}, err
		}
		verified = &p.Limits
	}
	return ContainerLifecycleStatus{State: state.Status, VerifiedLimits: verified, HierarchyLimits: hierarchy, ManagedContainer: &NativeContainerProfile{
		Name: p.Name, Version: p.Version, Runtime: p.Runtime, Socket: p.Socket, EngineID: p.EngineID,
		Container: state.ID, ImageID: p.ImageID,
	}}, nil
}
