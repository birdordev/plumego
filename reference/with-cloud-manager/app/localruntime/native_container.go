package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"with-cloud-manager/app/delivery"
)

type NativeContainerProfile struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Runtime   string `json:"runtime"`
	Socket    string `json:"socket"`
	EngineID  string `json:"engine_id"`
	Container string `json:"container"`
	ImageID   string `json:"image_id"`
}

type NativeContainerState struct {
	Container  string `json:"container"`
	Status     string `json:"status"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
}

type nativeContainer struct {
	NativeContainerProfile
	client *http.Client
	close  func()
}

type nativeContainerAction struct {
	from, to, endpoint string
}

func containerAction(action string) (nativeContainerAction, bool) {
	switch action {
	case "start":
		return nativeContainerAction{"exited", "running", "start"}, true
	case "stop":
		return nativeContainerAction{"running", "exited", "stop"}, true
	case "restart":
		return nativeContainerAction{"running", "running", "restart"}, true
	case "pause":
		return nativeContainerAction{"running", "paused", "pause"}, true
	case "resume":
		return nativeContainerAction{"paused", "running", "unpause"}, true
	default:
		return nativeContainerAction{}, false
	}
}

func (a nativeContainerAction) canStartFrom(status string) bool {
	return status == a.from || (a.endpoint == "start" && status == "created")
}

func (a nativeContainerAction) receiptState() string {
	if a.to == "exited" {
		return "stopped"
	}
	return a.to
}

func openNativeContainer(path string) (nativeContainer, error) {
	var profile NativeContainerProfile
	if delivery.DecodeFile(path, &profile) != nil || !validLabel.MatchString(profile.Name) ||
		!validLabel.MatchString(profile.Version) || !cleanAbsolute(profile.Socket) ||
		!validAssetID.MatchString(profile.EngineID) || !validSHA(profile.Container) ||
		!strings.HasPrefix(profile.ImageID, "sha256:") || !validSHA(strings.TrimPrefix(profile.ImageID, "sha256:")) ||
		(profile.Runtime != "docker" && profile.Runtime != "podman") {
		return nativeContainer{}, ErrInvalid
	}
	client, closeClient, err := localDockerClient(profile.Socket)
	if err != nil {
		return nativeContainer{}, err
	}
	return nativeContainer{profile, client, closeClient}, nil
}

func NativeEngineIdentity(ctx context.Context, runtime, socket string) (string, error) {
	if !cleanAbsolute(socket) || (runtime != "docker" && runtime != "podman" && runtime != "kiri") {
		return "", ErrInvalid
	}
	client, closeClient, err := localDockerClient(socket)
	if err != nil {
		return "", err
	}
	defer closeClient()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if runtime == "kiri" {
		id, err := runtimeIdentity(ctx, client, "docker")
		if err != nil || !strings.HasPrefix(id, "kiri-") {
			return "", errObservation
		}
		return id, nil
	}
	return runtimeIdentity(ctx, client, runtime)
}

func runtimeIdentity(ctx context.Context, client *http.Client, runtime string) (string, error) {
	info, err := readEngineInfo(ctx, client, "http://docker")
	var engine struct{ Components []struct{ Name string } }
	if err != nil {
		return "", err
	}
	if err := dockerGet(ctx, client, "http://docker", "/version", "", &engine); err != nil {
		return "", err
	}
	isPodman, isKiri := false, false
	for _, part := range engine.Components {
		if part.Name == "Kiri" {
			isKiri = true
		}
		if strings.Contains(strings.ToLower(part.Name), "podman") {
			isPodman = true
		}
	}
	if isKiri != (info.Kiri != nil) || isKiri && isPodman || len(engine.Components) == 0 || isPodman != (runtime == "podman") {
		return "", errObservation
	}
	if isPodman {
		// Podman compatibility responses do not expose a stable Docker engine ID.
		host, err := delivery.ServiceHostIdentity()
		if err != nil {
			return "", errors.Join(errObservation, err)
		}
		if !cleanAbsolute(info.DockerRootDir) || !validLabel.MatchString(info.Name) {
			return "", errObservation
		}
		return digest([]byte(strings.Join([]string{"podman", host, info.DockerRootDir, info.Name}, "\x00"))), nil
	}
	if !validAssetID.MatchString(info.ID) {
		return "", errObservation
	}
	return info.ID, nil
}

func (c nativeContainer) state(ctx context.Context) (NativeContainerState, error) {
	engine, err := runtimeIdentity(ctx, c.client, c.Runtime)
	if err != nil || engine != c.EngineID {
		return NativeContainerState{}, errObservation
	}
	var native struct {
		ID    string
		Image string
		State struct {
			Status     string
			StartedAt  string
			FinishedAt string
		}
	}
	if dockerGet(ctx, c.client, "http://docker", "/containers/"+c.Container+"/json", "", &native) != nil ||
		native.ID != c.Container || (native.Image != c.ImageID && "sha256:"+native.Image != c.ImageID) {
		return NativeContainerState{}, errObservation
	}
	return NativeContainerState{c.Container, native.State.Status, native.State.StartedAt, native.State.FinishedAt}, nil
}

func (c nativeContainer) plan(action, baseline string) (OperationPlan, error) {
	bound, err := json.Marshal(c.NativeContainerProfile)
	if err != nil {
		return OperationPlan{}, err
	}
	artifact := digest(bound)
	return OperationPlan{Kind: "site-container", Target: c.Name, Version: c.Version, Action: action, ArtifactSHA256: artifact,
		BaselineSHA256: baseline, SHA256: digest([]byte("site-container\x00" + action + "\x00" + artifact + "\x00" + baseline))}, nil
}

func nativeContainerRevision(state NativeContainerState) string {
	// The execution identity changes across restart but not across readbacks.
	return digest([]byte(strings.Join([]string{state.Container, state.Status, state.StartedAt, state.FinishedAt}, "\x00")))
}

func InspectNativeContainer(ctx context.Context, path string) (NativeContainerState, error) {
	c, err := openNativeContainer(path)
	if err != nil {
		return NativeContainerState{}, err
	}
	defer c.close()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return c.state(ctx)
}

func PlanNativeContainer(ctx context.Context, path, action string) (OperationPlan, error) {
	capability, ok := containerAction(action)
	if !ok {
		return OperationPlan{}, ErrInvalid
	}
	c, err := openNativeContainer(path)
	if err != nil {
		return OperationPlan{}, err
	}
	defer c.close()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	state, err := c.state(ctx)
	if err != nil {
		return OperationPlan{}, err
	}
	if !capability.canStartFrom(state.Status) {
		return OperationPlan{}, ErrConflict
	}
	return c.plan(action, nativeContainerRevision(state))
}

func nativeContainerOperation(ctx context.Context, path string, expected OperationPlan, execute bool, authorize func(context.Context) error) (string, bool, error) {
	action, ok := containerAction(expected.Action)
	if !ok {
		return "", false, operationError("plan", ErrInvalid)
	}
	c, err := openNativeContainer(path)
	if err != nil {
		return "", false, operationError("profile", err)
	}
	defer c.close()
	bound, err := c.plan(expected.Action, expected.BaselineSHA256)
	if err != nil || bound != expected {
		return "", false, operationError("plan", errors.Join(ErrConflict, err))
	}
	current, err := c.state(ctx)
	if err != nil {
		return "", false, operationError("readback", err)
	}
	receipt := func(actual NativeContainerState) string {
		if actual.Status != action.to || nativeContainerRevision(actual) == expected.BaselineSHA256 {
			return ""
		}
		return action.receiptState()
	}
	if !execute {
		return receipt(current), false, nil
	}
	if !action.canStartFrom(current.Status) || nativeContainerRevision(current) != expected.BaselineSHA256 {
		return "", false, operationError("plan", ErrConflict)
	}
	if authorize == nil {
		return "", false, operationError("authorization", ErrConflict)
	}
	if err := authorize(ctx); err != nil {
		return "", false, operationError("authorization", err)
	}
	again, err := c.state(ctx)
	if err != nil || current != again {
		return "", false, operationError("readback", errors.Join(ErrConflict, err))
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://docker/containers/"+c.Container+"/"+action.endpoint, nil)
	if err != nil {
		return "", false, operationError("request", err)
	}
	writeErr := operationError("engine_write", executeEngineWrite(c.client, request, 4096, nil))
	actual, err := c.state(ctx)
	if err != nil {
		return "", true, errors.Join(writeErr, operationError("readback", err))
	}
	result := receipt(actual)
	if result == "" {
		return "", true, errors.Join(writeErr, operationError("readback", ErrConflict))
	}
	return result, true, writeErr
}
