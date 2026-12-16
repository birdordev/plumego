package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"with-cloud-manager/app/delivery"
)

func composeSteps(action string) []string {
	switch action {
	case "start", "install":
		return []string{"up", "--detach", "--no-build", "--pull", "never", "--no-recreate"}
	case "recreate", "rollback":
		return []string{"up", "--detach", "--no-build", "--pull", "never", "--force-recreate"}
	case "stop":
		return []string{"stop", "--timeout", "25"}
	default:
		return nil
	}
}

type composeProfileEngine struct {
	runtime, sha string
}

func (e composeProfileEngine) matches(runtime, engine string) bool {
	return e.sha == "" || e.runtime == normalizedComposeRuntime(runtime) && e.sha == digest([]byte(engine))
}

func findComposeProfile(config collectorConfig, plan OperationPlan) (ComposeProfile, error) {
	var engine composeProfileEngine
	if plan.composeCatalogBound() {
		if plan.Kind == composeVolumeKind {
			manifest, ok := plan.composeVolumeCatalogManifest()
			if !ok {
				return ComposeProfile{}, ErrInvalid
			}
			engine = composeProfileEngine{manifest.Target.Runtime, manifest.EngineSHA}
		} else {
			manifest, ok := plan.composeCatalogManifest()
			if !ok {
				return ComposeProfile{}, ErrInvalid
			}
			engine = composeProfileEngine{manifest.Target.Runtime, manifest.Resolved.EngineSHA256}
		}
	}
	return findComposeProfileOnEngine(config, plan, engine)
}

func findComposeProfileOnEngine(config collectorConfig, plan OperationPlan, engine composeProfileEngine) (ComposeProfile, error) {
	if bundle, found, err := findComposeRevision(config, plan, engine); err != nil {
		return ComposeProfile{}, err
	} else if found {
		return registeredComposeProfile(config, plan, []string{bundle.Profile}, engine)
	}
	return registeredComposeProfile(config, plan, config.ComposeProfiles, engine)
}

func registeredComposeProfile(config collectorConfig, plan OperationPlan, files []string, engine composeProfileEngine) (ComposeProfile, error) {
	var profile ComposeProfile
	var loadErr error
	found := false
	for _, file := range files {
		raw, err := privateFile(file, 4096)
		if err != nil {
			return ComposeProfile{}, err
		}
		candidate, err := decodeComposeProfile(raw, plan.Target)
		if err != nil {
			loadErr = errors.Join(loadErr, err)
			continue
		}
		if candidate.Version != plan.Version || !engine.matches(candidate.Runtime, candidate.EngineID) {
			continue
		}
		if found {
			return ComposeProfile{}, ErrConflict
		}
		profile, found = candidate, true
	}
	if !found {
		return ComposeProfile{}, errors.Join(ErrMissing, loadErr)
	}
	if !config.allowsCompose(profile, plan) {
		return ComposeProfile{}, ErrConflict
	}
	return profile, nil
}

func composeOperation(ctx context.Context, config collectorConfig, op Operation, execute bool, beforeWrite operationGate) (_ string, _ bool, _ *ComposeDeploymentEvidence, retErr error) {
	plan := op.Plan
	catalog, catalogBound := plan.composeCatalogManifest()
	if plan.composeCatalogBound() && !catalogBound {
		return "", false, nil, operationError("plan", ErrInvalid)
	}
	if !catalogBound && delivery.IsComposeRevision(plan.Version) {
		if _, generated, err := findComposeRevision(config, plan, composeProfileEngine{}); err != nil || generated {
			return "", false, nil, operationError("plan", errors.Join(ErrConflict, err))
		}
	}
	var profile ComposeProfile
	var persist func(context.Context) error
	var err error
	if execute && catalog.Edit != nil {
		var cleanup func() error
		profile, persist, cleanup, err = openComposeEdit(ctx, config, catalog)
		if cleanup != nil {
			defer func() { retErr = errors.Join(retErr, operationError("revision_cleanup", cleanup())) }()
		}
	} else {
		profile, err = findComposeProfile(config, plan)
	}
	if err != nil {
		return "", false, nil, operationError("profile", err)
	}
	var tuning *delivery.ComposeTuning
	if catalogBound && delivery.IsComposeRevision(plan.Version) {
		bundle, err := delivery.ReadComposeBundle(filepath.Join(profile.Directory, "bundle.json"))
		if err != nil || bundle.Profile != filepath.Join(profile.Directory, "profile.json") ||
			bundle.Application.Version != plan.Version || bundle.SHA256 != catalog.Target.BundleSHA {
			return "", false, nil, operationError("revision", errors.Join(ErrConflict, err))
		}
		tuning = bundle.Application.Tuning
	}
	client, close, err := localDockerClient(profile.Socket)
	if err != nil {
		return "", false, nil, operationError("engine", err)
	}
	defer close()
	if err := profile.verifyEngine(ctx, client); err != nil {
		return "", false, nil, operationError("engine", err)
	}
	raw, err := profile.run(ctx, "config", "--format", "json")
	if err != nil {
		return "", false, nil, operationError("configuration", err)
	}
	described, probe, err := resolveComposePlan(profile, plan.Action, raw)
	expected := plan.SHA256
	if catalogBound {
		expected = catalog.Resolved.PlanSHA256
	}
	if err != nil || described.PlanSHA256 != expected || described.ArtifactDigest() != plan.ArtifactSHA256 {
		return "", false, nil, operationError("plan", errors.Join(errComposePlan, err))
	}
	if catalog.ReadinessVersion != "" && (probe == nil || probe.service != "web" || probe.port != catalog.Target.LoopbackPort || probe.version != catalog.ReadinessVersion) {
		return "", false, nil, operationError("plan", ErrConflict)
	}
	if catalog.Uninstall != nil {
		return executeComposeUninstall(ctx, config, profile, client, catalog, raw, execute, op.WriteAuthorizedAt != nil, beforeWrite)
	}
	frozen, cleanup, err := freezeCompose(profile, raw)
	if err != nil {
		return "", false, nil, operationError("staging", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("staging_cleanup", cleanup())) }()
	if err := verifyFrozenCompose(ctx, frozen.File, raw, described.ConfigSHA256, frozen.run); err != nil {
		return "", false, nil, operationError("staging", err)
	}
	stamp := ""
	if plan.Action == "install" || plan.Action == "recreate" || plan.Action == "rollback" {
		stamp = op.ID
	}
	if err := labelCompose(frozen.File, described.ConfigSHA256, stamp); err != nil {
		return "", false, nil, operationError("staging", err)
	}
	if err := profile.verifyEngine(ctx, client); err != nil {
		return "", false, nil, operationError("engine", err)
	}
	var writeErr error
	if execute {
		if plan.Action == "install" {
			if err := verifyComposeProjectEmpty(ctx, client, plan.Target); err != nil {
				return "", false, nil, operationError("plan", err)
			}
		}
		if beforeWrite == nil && (profile.Runtime == "podman" || catalogBound) {
			return "", false, nil, operationError("authorization", ErrConflict)
		}
		var dependencies composeCatalogDependencies
		var pulls []composePreparedPull
		if catalogBound {
			dependencies, pulls, err = prepareComposeCatalogExecution(ctx, config, profile, client, plan, catalog, raw)
			if err != nil {
				return "", false, nil, operationError("plan", err)
			}
		}
		if len(pulls) == 0 && beforeWrite != nil {
			if err := beforeWrite(ctx); err != nil {
				return "", false, nil, operationError("authorization", err)
			}
		}
		if len(pulls) != 0 {
			var dispatched bool
			dependencies, dispatched, err = runComposeCatalogImagePulls(ctx, profile, client, catalog, raw, dependencies, pulls, beforeWrite)
			if err != nil && !dispatched {
				return "", false, nil, err
			}
			if err != nil {
				return composeImagePreparationFailed, true, nil, err
			}
			if err := dryRunCompose(ctx, frozen.run, plan.Action); err != nil {
				return composeImagePreparationFailed, true, nil, operationError("staging", err)
			}
		}
		if persist != nil {
			if len(pulls) != 0 {
				if err := beforeWrite(ctx); err != nil {
					return composeImagePreparationFailed, true, nil, operationError("authorization", err)
				}
			}
			if err := persist(ctx); err != nil {
				return "", false, nil, operationError("revision", err)
			}
			if len(pulls) == 0 {
				if err := beforeWrite(ctx); err != nil {
					return "", false, nil, operationError("authorization", err)
				}
			}
		}
		if len(pulls) != 0 {
			if err := beforeWrite(ctx); err != nil {
				return composeImagePreparationFailed, true, nil, operationError("authorization", err)
			}
		}
		if catalogBound {
			if err := profile.verifyEngine(ctx, client); err != nil {
				return "", false, nil, operationError("engine", err)
			}
			observed, err := readComposeCatalogState(ctx, client, described, catalog.Target.LoopbackPort)
			if err != nil || observed.baseline != plan.BaselineSHA256 {
				return "", false, nil, operationError("plan", errors.Join(ErrConflict, err))
			}
			final, err := observeComposeCatalogDependencies(ctx, client, catalog, raw)
			if err != nil || !final.same(dependencies) {
				err = operationError("readback", errors.Join(ErrConflict, err))
				if len(pulls) != 0 {
					return composeImagePreparationFailed, true, nil, err
				}
				return "", false, nil, err
			}
		}
		writeErr = operationError("engine_write", runComposeAction(ctx, frozen, plan.Action))
	}
	state, err := observeCompose(ctx, client, described, stamp, probe)
	var mismatch *composeMismatch
	if errors.As(err, &mismatch) && catalog.ReadinessVersion != "" && stamp != "" && writeErr == nil && (execute || op.WriteAuthorizedAt != nil) {
		evidence, proofErr := composeExecutionEvidence(ctx, client, catalog, stamp, composeVersionMismatch, tuning)
		if proofErr == nil {
			proofErr = mismatch.verifyEvidence(ctx, client, evidence)
		}
		if proofErr == nil {
			if engineErr := profile.verifyEngine(ctx, client); engineErr != nil {
				return "", execute, nil, operationError("engine", engineErr)
			}
			return composeVersionMismatch, execute, evidence, operationError("readback", err)
		}
		return "", execute, nil, operationError("readback", errors.Join(err, proofErr))
	}
	if err != nil {
		return "", execute, nil, errors.Join(writeErr, operationError("readback", err))
	}
	if catalogBound && (plan.Action == "start" || plan.Action == "stop") {
		current, err := readComposeCatalogState(ctx, client, described, catalog.Target.LoopbackPort)
		if err != nil || current.instances != catalog.InstancesSHA {
			return "", execute, nil, errors.Join(writeErr, operationError("readback", errors.Join(ErrConflict, err)))
		}
	}
	if err := profile.verifyEngine(ctx, client); err != nil {
		return "", execute, nil, errors.Join(writeErr, operationError("engine", err))
	}
	if execute && !plan.matchesState(state) {
		var exit *exec.ExitError
		if catalogBound && stamp != "" && ctx.Err() == nil && errors.As(writeErr, &exit) && exit.ExitCode() > 0 {
			failed, err := observeFailedComposeDeployment(ctx, client, described, stamp)
			if err != nil {
				return "", true, nil, errors.Join(writeErr, operationError("readback", err))
			}
			if failed {
				if err := profile.verifyEngine(ctx, client); err != nil {
					return "", true, nil, errors.Join(writeErr, operationError("engine", err))
				}
				evidence, err := composeExecutionEvidence(ctx, client, catalog, stamp, composeDeploymentFailed, tuning)
				if err != nil {
					return "", true, nil, errors.Join(writeErr, operationError("readback", err))
				}
				return composeDeploymentFailed, true, evidence, writeErr
			}
		}
		return "", true, nil, errors.Join(writeErr, operationError("readback", ErrConflict))
	}
	if plan.matchesState(state) {
		evidence, err := composeExecutionEvidence(ctx, client, catalog, stamp, state, tuning)
		if err != nil {
			return "", execute, nil, errors.Join(writeErr, operationError("readback", err))
		}
		return state, execute, evidence, writeErr
	}
	return state, execute, nil, writeErr
}

func runComposeAction(ctx context.Context, profile ComposeProfile, action string) error {
	steps := composeSteps(action)
	if len(steps) == 0 {
		return errComposePlan
	}
	// 健康等待作用于实际启动的容器。预演中的容器尚未替换，也可能因旧实例不健康而阻止回滚。
	if steps[0] == "up" {
		steps = append(steps, "--wait", "--wait-timeout", "60")
	}
	if _, err := profile.run(ctx, steps...); err != nil {
		return err
	}
	return nil
}

func freezeCompose(profile ComposeProfile, config []byte) (ComposeProfile, func() error, error) {
	var model map[string]any
	if err := json.Unmarshal(config, &model); err != nil {
		return ComposeProfile{}, nil, errors.Join(errComposePlan, err)
	}
	if !portableComposeModel(model) {
		return ComposeProfile{}, nil, errComposePlan
	}
	raw, err := json.Marshal(model)
	if err != nil {
		return ComposeProfile{}, nil, err
	}
	dir, err := os.MkdirTemp("", "cmp-compose-execution-")
	if err != nil {
		return ComposeProfile{}, nil, err
	}
	cleanup := func() error { return os.RemoveAll(dir) }
	profile.File = filepath.Join(dir, "compose.json")
	profile.Environment = filepath.Join(dir, "empty.env")
	if err := os.WriteFile(profile.File, raw, 0600); err != nil {
		return ComposeProfile{}, nil, errors.Join(err, cleanup())
	}
	if err := os.WriteFile(profile.Environment, nil, 0600); err != nil {
		return ComposeProfile{}, nil, errors.Join(err, cleanup())
	}
	return profile, cleanup, nil
}

func verifyFrozenCompose(ctx context.Context, path string, config []byte, fingerprint string, run composeRunner) error {
	canonical, directErr := run(ctx, "config", "--format", "json")
	if directErr == nil && digest(canonical) == fingerprint {
		return nil
	}
	// 部分 Compose 版本输出的字面美元符已经转义。只在直接重载校验失败时试用旧版本转义方式。
	if !bytes.Contains(config, []byte("$")) {
		return errors.Join(errComposePlan, directErr)
	}
	var model map[string]any
	if err := json.Unmarshal(config, &model); err != nil {
		return errors.Join(errComposePlan, directErr, err)
	}
	encoded, err := json.Marshal(escapeCompose(model))
	if err != nil {
		return errors.Join(errComposePlan, directErr, err)
	}
	if err := os.WriteFile(path, encoded, 0600); err != nil {
		return errors.Join(errComposePlan, directErr, err)
	}
	canonical, err = run(ctx, "config", "--format", "json")
	if err != nil || digest(canonical) != fingerprint {
		return errors.Join(errComposePlan, directErr, err)
	}
	return nil
}

func escapeCompose(value any) any {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			value[key] = escapeCompose(child)
		}
	case []any:
		for i, child := range value {
			value[i] = escapeCompose(child)
		}
	case string:
		return strings.ReplaceAll(value, "$", "$$")
	}
	return value
}

func portableComposeModel(model map[string]any) bool {
	for _, key := range []string{"include", "configs", "secrets"} {
		if _, exists := model[key]; exists {
			return false
		}
	}
	services, ok := model["services"].(map[string]any)
	if !ok || len(services) == 0 {
		return false
	}
	for _, entry := range services {
		service, ok := entry.(map[string]any)
		if !ok {
			return false
		}
		image, _ := service["image"].(string)
		_, sha, pinned := strings.Cut(image, "@sha256:")
		if !pinned || !validSHA(sha) {
			return false
		}
		for _, key := range []string{"build", "env_file", "extends", "configs", "secrets", "develop", "volumes_from", "label_file", "profiles", "scale"} {
			if _, exists := service[key]; exists {
				return false
			}
		}
		if deploy, exists := service["deploy"]; exists {
			settings, ok := deploy.(map[string]any)
			if !ok || settings["replicas"] != nil && settings["replicas"] != float64(1) ||
				settings["mode"] != nil && settings["mode"] != "replicated" {
				return false
			}
		}
		if mounts, exists := service["volumes"]; exists {
			volumes, ok := mounts.([]any)
			if !ok {
				return false
			}
			for _, entry := range volumes {
				volume, ok := entry.(map[string]any)
				if !ok || volume["type"] != "volume" || volume["source"] == nil || volume["source"] == "" {
					return false
				}
			}
		}
	}
	return true
}

const composeVersionLabel = "dev.plumego.cloud-manager.compose-version"
const composeOperationLabel = "dev.plumego.cloud-manager.compose-operation"

func labelCompose(path, version, operation string) error {
	raw, err := privateFile(path, 512<<10)
	if err != nil {
		return err
	}
	var model struct {
		Services map[string]map[string]json.RawMessage `json:"services"`
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(raw, &model) != nil || json.Unmarshal(raw, &root) != nil {
		return errComposePlan
	}
	for _, service := range model.Services {
		labels := map[string]string{}
		if old := service["labels"]; old != nil && (json.Unmarshal(old, &labels) != nil || labels == nil) {
			return errComposePlan
		}
		if _, set := labels[composeVersionLabel]; set {
			return errComposePlan
		}
		if _, set := labels[composeOperationLabel]; set {
			return errComposePlan
		}
		labels[composeVersionLabel] = version
		if operation != "" {
			labels[composeOperationLabel] = operation
		}
		encoded, err := json.Marshal(labels)
		if err != nil {
			return err
		}
		service["labels"] = encoded
	}
	encoded, err := json.Marshal(model.Services)
	if err != nil {
		return err
	}
	root["services"] = encoded
	raw, err = json.Marshal(root)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0600)
}

type composeContainer struct {
	ID     string
	State  string
	Labels map[string]string
}

func composeContainers(ctx context.Context, client *http.Client, project string) ([]composeContainer, error) {
	filters, err := json.Marshal(map[string][]string{"label": {projectLabel + "=" + project}})
	if err != nil {
		return nil, err
	}
	var containers []composeContainer
	query := url.Values{"filters": {string(filters)}, "all": {"1"}}.Encode()
	err = dockerGet(ctx, client, "http://docker", "/containers/json", query, &containers)
	return containers, err
}

func verifyComposeProjectEmpty(ctx context.Context, client *http.Client, project string) error {
	containers, err := composeContainers(ctx, client, project)
	if err != nil {
		return err
	}
	if len(containers) != 0 {
		return errComposePlan
	}
	return nil
}

func observeCompose(ctx context.Context, client *http.Client, plan ComposePlan, stamp string, probe *composeVersionProbe) (string, error) {
	project := plan.Project
	containers, err := composeContainers(ctx, client, project)
	if err != nil {
		return "", err
	}
	allStopped, allRunning := true, true
	seen := make(map[string]int, len(plan.Services))
	workloads := make([]composeContainer, 0, len(plan.Services))
	for _, container := range containers {
		if strings.EqualFold(container.Labels["com.docker.compose.oneoff"], "true") {
			continue
		}
		service := container.Labels[serviceLabel]
		if container.Labels[projectLabel] != project || !hasName(plan.Services, service) {
			return "", ErrConflict
		}
		seen[service]++
		workloads = append(workloads, container)
		allStopped = allStopped && (container.State == "exited" || container.State == "created")
		allRunning = allRunning && seen[service] == 1 && container.State == "running" && container.Labels[composeVersionLabel] == plan.ConfigSHA256 &&
			(stamp == "" || container.Labels[composeOperationLabel] == stamp)
	}
	if allStopped {
		return "stopped", nil
	}
	if allRunning && len(seen) == len(plan.Services) {
		for _, container := range workloads {
			observed, err := inspectComposeContainer(ctx, client, container)
			if err != nil || !observed.ready() {
				return "", err
			}
			if probe != nil && plan.Action != "stop" && container.Labels[serviceLabel] == probe.service {
				if err := probe.verify(ctx, client, container, observed); err != nil {
					return "", err
				}
			}
		}
		return "running", nil
	}
	return "", nil
}
