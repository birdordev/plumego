package localruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

func composeSteps(action string) []string {
	switch action {
	case "start", "install":
		return []string{"up", "--detach", "--no-build", "--pull", "never", "--no-recreate", "--wait", "--wait-timeout", "60"}
	case "recreate", "rollback":
		return []string{"up", "--detach", "--no-build", "--pull", "never", "--force-recreate", "--wait", "--wait-timeout", "60"}
	case "stop":
		return []string{"stop", "--timeout", "25"}
	default:
		return nil
	}
}

func findComposeProfile(config collectorConfig, plan OperationPlan) (ComposeProfile, bool) {
	if config.Docker == nil || !hasName(config.Docker.Projects, plan.Target) {
		return ComposeProfile{}, false
	}
	var profile ComposeProfile
	found := false
	for _, file := range config.ComposeProfiles {
		raw, err := privateFile(file, 4096)
		if err != nil {
			return ComposeProfile{}, false
		}
		candidate, err := decodeComposeProfile(raw, plan.Target)
		if err != nil || candidate.Version != plan.Version {
			continue
		}
		if found {
			return ComposeProfile{}, false
		}
		profile, found = candidate, true
	}
	if !found || profile.Socket != config.Docker.Socket || profile.EngineID != config.Docker.EngineID {
		return ComposeProfile{}, false
	}
	return profile, true
}

func composeOperation(ctx context.Context, config collectorConfig, op Operation, execute bool, beforeWrite operationGate) (state string, dispatched bool) {
	plan := op.Plan
	profile, found := findComposeProfile(config, plan)
	if !found {
		return "", false
	}
	client, close, err := localDockerClient(profile.Socket)
	if err != nil {
		return "", false
	}
	defer close()
	checkEngine := func(ctx context.Context) bool {
		return checkComposeEngine(ctx, client, profile.EngineID)
	}
	if !checkEngine(ctx) {
		return "", false
	}
	raw, err := profile.run(ctx, "config", "--format", "json")
	if err != nil {
		return "", false
	}
	described, err := describeComposePlan(profile, plan.Action, raw)
	if err != nil || described.PlanSHA256 != plan.SHA256 || described.ConfigSHA256 != plan.ArtifactSHA256 {
		return "", false
	}
	frozen, cleanup, err := freezeCompose(profile, raw)
	if err != nil {
		return "", false
	}
	defer cleanup()
	canonical, err := frozen.run(ctx, "config", "--format", "json")
	if err != nil || digest(canonical) != described.ConfigSHA256 {
		return "", false
	}
	stamp := ""
	if plan.Action == "install" || plan.Action == "recreate" || plan.Action == "rollback" {
		stamp = op.ID
	}
	if err := labelCompose(frozen.File, described.ConfigSHA256, stamp); err != nil || !checkEngine(ctx) {
		return "", false
	}

	if execute {
		if plan.Action == "install" && !composeAbsent(ctx, client, plan.Target) {
			return "", false
		}
		if !beforeWrite.allowed(ctx) {
			return "", false
		}
		// 进入原生操作后，进程退出和网络失败都只能通过观测确认结果。
		dispatched = true
		// 即使命令返回错误，目标也可能已收敛。
		commandErr := runComposeAction(ctx, frozen, plan.Action)
		state = observeCompose(ctx, client, described, stamp)
		if commandErr != nil && !plan.matchesState(state) {
			return "", true
		}
	} else {
		state = observeCompose(ctx, client, described, stamp)
	}
	if !checkEngine(ctx) {
		return "", dispatched
	}
	return state, dispatched
}

func runComposeAction(ctx context.Context, profile ComposeProfile, action string) error {
	if _, err := profile.run(ctx, composeSteps(action)...); err != nil {
		return err
	}
	return nil
}

func freezeCompose(profile ComposeProfile, config []byte) (ComposeProfile, func(), error) {
	var model map[string]any
	if json.Unmarshal(config, &model) != nil || !portableComposeModel(model) {
		return ComposeProfile{}, nil, errComposePlan
	}
	raw, err := json.Marshal(escapeCompose(model))
	if err != nil {
		return ComposeProfile{}, nil, err
	}
	dir, err := os.MkdirTemp("", "cmp-compose-execution-")
	if err != nil {
		return ComposeProfile{}, nil, errComposePlan
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	profile.File = filepath.Join(dir, "compose.json")
	profile.Environment = filepath.Join(dir, "empty.env")
	if os.WriteFile(profile.File, raw, 0600) != nil || os.WriteFile(profile.Environment, nil, 0600) != nil {
		cleanup()
		return ComposeProfile{}, nil, errComposePlan
	}
	return profile, cleanup, nil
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
	State  string
	Status string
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

func composeAbsent(ctx context.Context, client *http.Client, project string) bool {
	containers, err := composeContainers(ctx, client, project)
	return err == nil && len(containers) == 0
}

func observeCompose(ctx context.Context, client *http.Client, plan ComposePlan, stamp string) string {
	project := plan.Project
	containers, err := composeContainers(ctx, client, project)
	if err != nil {
		return ""
	}
	allStopped, allRunning := true, true
	seen := make(map[string]int, len(plan.Services))
	for _, container := range containers {
		if strings.EqualFold(container.Labels["com.docker.compose.oneoff"], "true") {
			continue
		}
		service := container.Labels[serviceLabel]
		if container.Labels[projectLabel] != project || !hasName(plan.Services, service) {
			return ""
		}
		seen[service]++
		allStopped = allStopped && (container.State == "exited" || container.State == "created")
		allRunning = allRunning && seen[service] == 1 && container.State == "running" && container.Labels[composeVersionLabel] == plan.ConfigSHA256 &&
			(stamp == "" || container.Labels[composeOperationLabel] == stamp) &&
			!strings.Contains(container.Status, "(unhealthy)") && !strings.Contains(container.Status, "(health: starting)")
	}
	if allStopped {
		return "stopped"
	}
	if allRunning && len(seen) == len(plan.Services) {
		return "running"
	}
	return ""
}
