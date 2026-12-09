package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"
)

const composeVolumeKind = "compose-volume"
const composeVolumeRemove = "remove-volume"

type volumeTarget struct {
	name     string
	artifact string
}

func volumeConfiguration(ctx context.Context, profile ComposeProfile, volume string) (volumeTarget, error) {
	config, err := profile.run(ctx, "config", "--format", "json")
	if err != nil {
		return volumeTarget{}, errComposePlan
	}
	var model struct {
		Name    string
		Volumes map[string]struct {
			Name       string
			External   bool
			Driver     string
			DriverOpts map[string]json.RawMessage `json:"driver_opts"`
		}
	}
	if json.Unmarshal(config, &model) != nil || model.Name != profile.Project || !validLabel.MatchString(volume) {
		return volumeTarget{}, errComposePlan
	}
	target, exists := model.Volumes[volume]
	if !exists || target.External || !validLabel.MatchString(target.Name) ||
		target.Driver != "" && target.Driver != "local" || len(target.DriverOpts) != 0 {
		return volumeTarget{}, errComposePlan
	}
	return volumeTarget{name: target.Name, artifact: digest(config)}, nil
}

type volumeObservation struct {
	Name      string
	Driver    string
	Scope     string
	CreatedAt time.Time
	Labels    map[string]string
	Options   map[string]string
}

func readComposeVolume(ctx context.Context, client *http.Client, project, logical, name string) (string, error) {
	var volume volumeObservation
	err := dockerGet(ctx, client, "http://docker", "/volumes/"+url.PathEscape(name), "", &volume)
	if errors.Is(err, errDockerAbsent) {
		return "", nil
	}
	if err != nil || volume.Name != name || volume.Driver != "local" || volume.Scope != "local" ||
		len(volume.Options) != 0 || volume.CreatedAt.IsZero() ||
		volume.Labels[projectLabel] != project || volume.Labels[volumeLabel] != logical {
		return "", errComposePlan
	}
	proof, err := json.Marshal(volume)
	if err != nil {
		return "", errComposePlan
	}
	return digest(proof), nil
}

func volumePlan(profile ComposeProfile, target volumeTarget, volume, baseline string) (OperationPlan, error) {
	plan := OperationPlan{Kind: composeVolumeKind, Target: profile.Project, Resource: volume, Action: composeVolumeRemove,
		Version: profile.Version, ArtifactSHA256: target.artifact, BaselineSHA256: baseline}
	wire, err := json.Marshal(struct {
		OperationPlan
		Engine string
		Name   string
	}{plan, digest([]byte(profile.EngineID)), target.name})
	if err != nil {
		return OperationPlan{}, err
	}
	plan.SHA256 = digest(wire)
	if !plan.valid() {
		return OperationPlan{}, errComposePlan
	}
	return plan, nil
}

func volumeHasNoReferences(ctx context.Context, client *http.Client, name string) bool {
	filter, err := json.Marshal(map[string][]string{"volume": {name}})
	if err != nil {
		return false
	}
	query := url.Values{"all": {"1"}, "filters": {string(filter)}}.Encode()
	var items []json.RawMessage
	return dockerGet(ctx, client, "http://docker", "/containers/json", query, &items) == nil && items != nil && len(items) == 0
}

func checkComposeEngine(ctx context.Context, client *http.Client, engineID string) bool {
	var engine struct{ ID string }
	return dockerGet(ctx, client, "http://docker", "/info", "", &engine) == nil && engine.ID == engineID
}

func previewComposeVolume(ctx context.Context, client *http.Client, profile ComposeProfile, logical string) (OperationPlan, error) {
	target, err := volumeConfiguration(ctx, profile, logical)
	if err != nil || !checkComposeEngine(ctx, client, profile.EngineID) {
		return OperationPlan{}, errComposePlan
	}
	fingerprint, err := readComposeVolume(ctx, client, profile.Project, logical, target.name)
	if err != nil || fingerprint == "" || !volumeHasNoReferences(ctx, client, target.name) ||
		!checkComposeEngine(ctx, client, profile.EngineID) {
		return OperationPlan{}, errComposePlan
	}
	return volumePlan(profile, target, logical, fingerprint)
}

func removeComposeVolumeOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, beforeWrite operationGate) (string, bool) {
	plan := op.Plan
	profile, ok := findComposeProfile(cfg, plan)
	if !ok {
		return "", false
	}
	client, close, err := localDockerClient(profile.Socket)
	if err != nil {
		return "", false
	}
	defer close()
	target, err := volumeConfiguration(ctx, profile, plan.Resource)
	if err != nil || !checkComposeEngine(ctx, client, profile.EngineID) {
		return "", false
	}
	described, err := volumePlan(profile, target, plan.Resource, plan.BaselineSHA256)
	if err != nil || described != plan {
		return "", false
	}
	baseline, err := readComposeVolume(ctx, client, profile.Project, plan.Resource, target.name)
	if err != nil {
		return "", false
	}
	if baseline == "" && checkComposeEngine(ctx, client, profile.EngineID) {
		return "absent", false
	}
	if !execute || baseline != plan.BaselineSHA256 || !volumeHasNoReferences(ctx, client, target.name) ||
		!beforeWrite.allowed(ctx) || !checkComposeEngine(ctx, client, profile.EngineID) {
		return "", false
	}
	fingerprint, err := readComposeVolume(ctx, client, profile.Project, plan.Resource, target.name)
	if err != nil || fingerprint != baseline {
		return "", false
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodDelete, "http://docker/volumes/"+url.PathEscape(target.name)+"?force=false", nil)
	if err != nil {
		return "", false
	}
	response, sendErr := client.Do(request)
	if sendErr == nil {
		_ = response.Body.Close()
	}
	fingerprint, err = readComposeVolume(ctx, client, profile.Project, plan.Resource, target.name)
	if err == nil && fingerprint == "" && checkComposeEngine(ctx, client, profile.EngineID) {
		return "absent", true
	}
	return "", true
}
