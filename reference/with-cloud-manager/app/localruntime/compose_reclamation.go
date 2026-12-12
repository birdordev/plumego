package localruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

type composeReclaimResource struct {
	ID     string
	Name   string
	Driver string
	Scope  string
	Labels map[string]string
}

type composeReclaimSnapshot struct {
	containers []composeContainer
	networks   []composeReclaimResource
}

func reclaimComposeRuntime(ctx context.Context, cfg collectorConfig, plan OperationPlan, execute bool, authorize operationGate) (string, bool) {
	profile, err := findComposeProfile(cfg, plan)
	if err != nil {
		return "", false
	}
	client, close, err := localDockerClient(profile.Socket)
	if err != nil {
		return "", false
	}
	defer close()
	if !profile.matchesEngine(ctx, client) {
		return "", false
	}
	raw, err := profile.run(ctx, "config", "--format", "json")
	if err != nil {
		return "", false
	}
	approved, err := describeComposePlan(profile, "stop", raw)
	if err != nil || approved.PlanSHA256 != plan.SHA256 || approved.ArtifactDigest() != plan.ArtifactSHA256 {
		return "", false
	}
	networks, ok := composeReclaimNetworks(raw)
	if !ok {
		return "", false
	}
	current, ok := readComposeReclaimSnapshot(ctx, client, approved, networks)
	if !ok {
		return "", false
	}
	if len(current.containers)+len(current.networks) == 0 {
		return "reclaimed", false
	}
	owned := make(map[string]bool, len(current.containers))
	for _, container := range current.containers {
		owned[container.ID] = true
	}
	for _, network := range current.networks {
		if !verifyComposeReclaimNetwork(ctx, client, network, owned) {
			return "", false
		}
	}
	if !execute {
		return "pending", false
	}
	if authorize == nil || !current.stopped() {
		return "", false
	}
	wrote := false
	for _, container := range current.containers {
		if !profile.matchesEngine(ctx, client) || authorize(ctx) != nil {
			return "", wrote
		}
		wrote = true
		if !deleteComposeRuntimeObject(ctx, client, "/containers/"+container.ID+"?force=false&v=false") {
			return "", wrote
		}
	}
	remaining, ok := readComposeReclaimSnapshot(ctx, client, approved, networks)
	if !ok || len(remaining.containers) != 0 {
		return "", wrote
	}
	for _, network := range remaining.networks {
		if !profile.matchesEngine(ctx, client) || authorize(ctx) != nil || !verifyComposeReclaimNetwork(ctx, client, network, nil) {
			return "", wrote
		}
		wrote = true
		if !deleteComposeRuntimeObject(ctx, client, "/networks/"+network.ID) {
			return "", wrote
		}
	}
	final, ok := readComposeReclaimSnapshot(ctx, client, approved, networks)
	if !ok || len(final.containers)+len(final.networks) != 0 || !profile.matchesEngine(ctx, client) {
		return "", wrote
	}
	return "reclaimed", wrote
}

func composeReclaimNetworks(raw []byte) (map[string]string, bool) {
	var model struct {
		Networks map[string]struct {
			Name     string
			External bool
		}
	}
	if json.Unmarshal(raw, &model) != nil {
		return nil, false
	}
	result := make(map[string]string, len(model.Networks))
	for role, network := range model.Networks {
		if network.External {
			continue
		}
		if !validLabel.MatchString(role) || !validLabel.MatchString(network.Name) {
			return nil, false
		}
		result[role] = network.Name
	}
	return result, true
}

func readComposeReclaimSnapshot(ctx context.Context, client *http.Client, plan ComposePlan, networks map[string]string) (composeReclaimSnapshot, bool) {
	var result composeReclaimSnapshot
	containers, err := composeContainers(ctx, client, plan.Project)
	if err != nil {
		return result, false
	}
	seen := make(map[string]bool, len(containers))
	for _, container := range containers {
		service := container.Labels[serviceLabel]
		if !validSHA(container.ID) || !hasName(plan.Services, service) || seen[service] ||
			container.Labels[projectLabel] != plan.Project || container.Labels[composeVersionLabel] != plan.ConfigSHA256 ||
			strings.EqualFold(container.Labels["com.docker.compose.oneoff"], "true") {
			return result, false
		}
		seen[service] = true
	}
	result.containers = containers
	body, err := json.Marshal(map[string][]string{"label": {projectLabel + "=" + plan.Project}})
	if err != nil {
		return result, false
	}
	query := url.Values{"filters": {string(body)}}.Encode()
	if err := dockerGet(ctx, client, "http://docker", "/networks", query, &result.networks); err != nil {
		return result, false
	}
	clear(seen)
	for _, network := range result.networks {
		role := network.Labels[networkLabel]
		if !validSHA(network.ID) || network.Labels[projectLabel] != plan.Project ||
			networks[role] == "" || networks[role] != network.Name || seen[role] ||
			network.Driver != "bridge" || network.Scope != "local" {
			return result, false
		}
		seen[role] = true
	}
	return result, true
}

func (s composeReclaimSnapshot) stopped() bool {
	for _, container := range s.containers {
		if container.State != "exited" && container.State != "created" {
			return false
		}
	}
	return true
}

func verifyComposeReclaimNetwork(ctx context.Context, client *http.Client, expected composeReclaimResource, owned map[string]bool) bool {
	var result struct {
		composeReclaimResource
		Containers map[string]json.RawMessage
	}
	if err := dockerGet(ctx, client, "http://docker", "/networks/"+expected.ID, "", &result); err != nil {
		return false
	}
	if result.ID != expected.ID || result.Name != expected.Name || result.Driver != expected.Driver || result.Scope != expected.Scope ||
		result.Labels[projectLabel] != expected.Labels[projectLabel] || result.Labels[networkLabel] != expected.Labels[networkLabel] {
		return false
	}
	for id := range result.Containers {
		if !owned[id] {
			return false
		}
	}
	return true
}

func deleteComposeRuntimeObject(ctx context.Context, client *http.Client, path string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, "http://docker"+path, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound
}
