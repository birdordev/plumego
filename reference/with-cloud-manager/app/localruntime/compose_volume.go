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
		return volumeTarget{}, errors.Join(errComposePlan, ErrConflict)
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

func readEngineVolume(ctx context.Context, client *http.Client, runtime, name string) (volumeObservation, error) {
	var volume volumeObservation
	path := "/volumes/" + url.PathEscape(name)
	if runtime == "podman" {
		// Podman's compatibility response truncates the creation time to seconds.
		path = "/v4.0.0/libpod" + path + "/json"
	}
	err := dockerGet(ctx, client, "http://docker", path, "", &volume)
	return volume, err
}

func (p ComposeProfile) inspectVolume(ctx context.Context, client *http.Client, logical, name string) (string, error) {
	volume, err := readEngineVolume(ctx, client, p.Runtime, name)
	if errors.Is(err, errDockerAbsent) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if volume.Name != name || volume.Driver != "local" || volume.Scope != "local" ||
		len(volume.Options) != 0 || volume.CreatedAt.IsZero() ||
		volume.Labels[projectLabel] != p.Project || volume.Labels[volumeLabel] != logical {
		return "", errors.Join(errComposePlan, ErrConflict)
	}
	proof, err := json.Marshal(volume)
	if err != nil {
		return "", errComposePlan
	}
	return digest(proof), nil
}

func volumePlan(profile ComposeProfile, target volumeTarget, volume, baseline string, catalog *composeCatalogTarget) (OperationPlan, error) {
	plan := OperationPlan{Kind: composeVolumeKind, Target: profile.Project, Resource: volume, Action: composeVolumeRemove,
		Version: profile.Version, ArtifactSHA256: target.artifact, BaselineSHA256: baseline}
	if catalog != nil {
		body, err := json.Marshal(composeVolumeCatalogManifest{Target: *catalog, Name: target.name, EngineSHA: digest([]byte(profile.EngineID))})
		if err != nil {
			return OperationPlan{}, err
		}
		plan.Manifest = string(body)
		plan.SHA256 = plan.composeCatalogFingerprint()
		if !plan.valid() {
			return OperationPlan{}, errComposePlan
		}
		return plan, nil
	}
	wire, err := json.Marshal(struct {
		OperationPlan
		Engine  string
		Name    string
		Runtime string `json:"runtime,omitempty"`
	}{plan, digest([]byte(profile.EngineID)), target.name, profile.Runtime})
	if err != nil {
		return OperationPlan{}, err
	}
	plan.SHA256 = digest(wire)
	if !plan.valid() {
		return OperationPlan{}, errComposePlan
	}
	return plan, nil
}

func (p ComposeProfile) checkVolumeUnused(ctx context.Context, client *http.Client, name string) error {
	if p.Runtime == "podman" {
		attached, err := (resourceEngine{client: client}).resourceAttached(ctx, engineResourceTarget{kind: "volume", name: name}, "")
		if err != nil {
			return err
		}
		if attached {
			return errors.Join(errComposePlan, ErrConflict)
		}
		return nil
	}
	filter, err := json.Marshal(map[string][]string{"volume": {name}})
	if err != nil {
		return err
	}
	query := url.Values{"all": {"1"}, "filters": {string(filter)}}.Encode()
	var items []json.RawMessage
	if err := dockerGet(ctx, client, "http://docker", "/containers/json", query, &items); err != nil {
		return err
	}
	if items == nil {
		return errComposePlan
	}
	if len(items) != 0 {
		return errors.Join(errComposePlan, ErrConflict)
	}
	return nil
}

func previewComposeVolume(ctx context.Context, client *http.Client, profile ComposeProfile, logical string, catalog *composeCatalogTarget) (OperationPlan, error) {
	target, err := volumeConfiguration(ctx, profile, logical)
	if err != nil {
		return OperationPlan{}, err
	}
	if err := profile.verifyEngine(ctx, client); err != nil {
		return OperationPlan{}, errors.Join(errComposePlan, err)
	}
	fingerprint, err := profile.inspectVolume(ctx, client, logical, target.name)
	if err != nil {
		return OperationPlan{}, errors.Join(errComposePlan, err)
	}
	if fingerprint == "" {
		return OperationPlan{}, errors.Join(errComposePlan, ErrConflict)
	}
	if err := profile.checkVolumeUnused(ctx, client, target.name); err != nil {
		return OperationPlan{}, errors.Join(errComposePlan, err)
	}
	if err := profile.verifyEngine(ctx, client); err != nil {
		return OperationPlan{}, errors.Join(errComposePlan, err)
	}
	return volumePlan(profile, target, logical, fingerprint, catalog)
}

func removeComposeVolumeOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, beforeWrite operationGate) (string, bool, error) {
	plan := op.Plan
	profile, err := findComposeProfile(cfg, plan)
	if err != nil {
		return "", false, err
	}
	client, close, err := localDockerClient(profile.Socket)
	if err != nil {
		return "", false, err
	}
	defer close()
	target, err := volumeConfiguration(ctx, profile, plan.Resource)
	if err != nil {
		return "", false, err
	}
	var catalog *composeCatalogTarget
	if plan.composeCatalogBound() {
		m, ok := plan.composeVolumeCatalogManifest()
		if !ok || m.Target.Runtime != normalizedComposeRuntime(profile.Runtime) {
			return "", false, errComposePlan
		}
		catalog = &m.Target
	}
	described, err := volumePlan(profile, target, plan.Resource, plan.BaselineSHA256, catalog)
	if err != nil || described != plan {
		return "", false, errors.Join(errComposePlan, err)
	}
	if err := profile.verifyEngine(ctx, client); err != nil {
		return "", false, operationError("engine", err)
	}
	baseline, err := profile.inspectVolume(ctx, client, plan.Resource, target.name)
	if err != nil {
		return "", false, operationError("readback", err)
	}
	if baseline == "" {
		if catalog != nil && execute {
			return "", false, operationError("readback", errComposePlan)
		}
		if err := profile.verifyEngine(ctx, client); err != nil {
			return "", false, operationError("engine", err)
		}
		return "absent", false, nil
	}
	if !execute {
		return "", false, nil
	}
	if baseline != plan.BaselineSHA256 {
		return "", false, errComposePlan
	}
	if beforeWrite == nil {
		return "", false, operationError("authorization", ErrConflict)
	}
	if catalog != nil {
		if err := verifyComposeVolumeCatalog(cfg, profile, *catalog); err != nil {
			return "", false, operationError("authorization", err)
		}
	}
	if err := beforeWrite(ctx); err != nil {
		return "", false, operationError("authorization", err)
	}
	if err := profile.verifyEngine(ctx, client); err != nil {
		return "", false, operationError("engine", err)
	}
	if err := profile.checkVolumeUnused(ctx, client, target.name); err != nil {
		return "", false, operationError("readback", err)
	}
	fingerprint, err := profile.inspectVolume(ctx, client, plan.Resource, target.name)
	if err != nil || fingerprint != baseline {
		return "", false, operationError("readback", errors.Join(errComposePlan, err))
	}
	state, err := profile.deleteVolume(ctx, client, plan.Resource, target.name)
	return state, true, err
}

func (p ComposeProfile) deleteVolume(ctx context.Context, client *http.Client, logical, name string) (string, error) {
	engine := resourceEngine{client: client}
	writeErr := operationError("engine_write", engine.sendResource(ctx, http.MethodDelete,
		"/volumes/"+url.PathEscape(name)+"?force=false", nil, false, ""))
	fingerprint, err := p.inspectVolume(ctx, client, logical, name)
	if err != nil || fingerprint != "" {
		return "", errors.Join(writeErr, operationError("readback", errors.Join(errComposePlan, err)))
	}
	if err := p.verifyEngine(ctx, client); err != nil {
		return "", errors.Join(writeErr, operationError("engine", err))
	}
	return "absent", writeErr
}
