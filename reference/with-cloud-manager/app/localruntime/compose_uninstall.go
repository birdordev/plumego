package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"with-cloud-manager/app/delivery"
)

const (
	composeUninstallAction    = "uninstall"
	composeUninstalled        = "uninstalled"
	maxComposeRetainedVolumes = 16
)

type composeUninstallObject struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

type composeUninstallPlan struct {
	Containers       []composeUninstallObject `json:"containers,omitempty"`
	Networks         []composeUninstallObject `json:"networks,omitempty"`
	RetainedVolumes  []composeUninstallObject `json:"retained_volumes,omitempty"`
	ExternalNetworks []composeUninstallObject `json:"external_networks,omitempty"`
}

func composeCatalogAction(action string) bool {
	return action == composeUninstallAction || len(composeSteps(action)) > 0
}

func (r composeUninstallPlan) same(other composeUninstallPlan) bool {
	return slices.Equal(r.Containers, other.Containers) && slices.Equal(r.Networks, other.Networks) &&
		slices.Equal(r.RetainedVolumes, other.RetainedVolumes) && slices.Equal(r.ExternalNetworks, other.ExternalNetworks)
}

func (r composeUninstallPlan) empty() bool { return len(r.Containers)+len(r.Networks) == 0 }

func (r composeUninstallPlan) valid(services []string) bool {
	return !r.empty() && validComposeUninstallObjects(r.Containers, len(services)) &&
		validComposeUninstallObjects(r.Networks, 4) && validComposeUninstallObjects(r.ExternalNetworks, 4) &&
		validComposeUninstallObjects(r.RetainedVolumes, maxComposeRetainedVolumes) &&
		!slices.ContainsFunc(r.Networks, func(n composeUninstallObject) bool {
			return slices.ContainsFunc(r.ExternalNetworks, func(e composeUninstallObject) bool { return e.ID == n.ID || e.Name == n.Name })
		}) &&
		!slices.ContainsFunc(r.Containers, func(c composeUninstallObject) bool { return !slices.Contains(services, c.Name) })
}

func validComposeUninstallObjects(objects []composeUninstallObject, limit int) bool {
	if len(objects) > limit {
		return false
	}
	ids := make(map[string]bool, len(objects))
	for i, item := range objects {
		if !validLabel.MatchString(item.Name) || !validSHA(item.ID) || ids[item.ID] ||
			i > 0 && objects[i-1].Name >= item.Name {
			return false
		}
		ids[item.ID] = true
	}
	return true
}

func (r composeUninstallPlan) baseline() string {
	// 每种资源的 ID 都有固定的摘要格式，名称不含分隔符。
	var data strings.Builder
	data.WriteString("compose-uninstall-v1")
	for _, list := range [][]composeUninstallObject{r.Containers, r.Networks, r.ExternalNetworks, r.RetainedVolumes} {
		data.WriteByte(0)
		for _, item := range list {
			data.WriteString(item.Name)
			data.WriteByte(0)
			data.WriteString(item.ID)
			data.WriteByte(0)
		}
	}
	return digest([]byte(data.String()))
}

func prepareComposeUninstall(ctx context.Context, work composeCatalogInput, target composeCatalogTarget, profile ComposeProfile,
	entry composeCatalogEntry,
) (*OperationPlan, error) {
	client, closeClient, err := localDockerClient(profile.Socket)
	if err != nil {
		return nil, err
	}
	defer closeClient()
	if err := profile.verifyEngine(ctx, client); err != nil {
		return nil, err
	}
	if err := checkComposeUninstallGateways(ctx, entry, target.LoopbackPort); err != nil {
		return nil, err
	}
	raw, err := profile.run(ctx, "config", "--format", "json")
	if err != nil {
		return nil, err
	}
	resolved, err := describeComposePlan(profile, target.Action, raw)
	if err != nil {
		return nil, err
	}
	removal, err := readComposeUninstall(ctx, client, resolved, target.LoopbackPort, raw, nil, false)
	if err != nil || !removal.valid(resolved.Services) {
		return nil, errors.Join(ErrConflict, err)
	}
	if err := profile.verifyEngine(ctx, client); err != nil {
		return nil, err
	}
	images, _, err := composeCatalogResources(raw, resolved)
	if err != nil {
		return nil, err
	}
	base := removal.baseline()
	m := composeCatalogManifest{Target: target, Resolved: resolved, CurrentConfigSHA: resolved.ConfigSHA256,
		InstancesSHA: base, DependenciesSHA: base, Images: images, Uninstall: &removal}
	body, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	plan := OperationPlan{Kind: "compose", Target: target.Project, Version: target.Version, Action: target.Action,
		ArtifactSHA256: resolved.ArtifactDigest(), BaselineSHA256: base, Manifest: string(body)}
	plan.SHA256 = plan.composeCatalogFingerprint()
	if !work.matchesPlan(plan) {
		return nil, ErrConflict
	}
	return &plan, nil
}

func checkComposeUninstallGateways(ctx context.Context, entry composeCatalogEntry, port int) error {
	for _, path := range entry.uninstallGateways {
		if err := delivery.CheckGatewayOriginUnused(ctx, path, port); err != nil {
			return errors.Join(ErrConflict, err)
		}
	}
	return nil
}

func executeComposeUninstall(ctx context.Context, cfg collectorConfig, profile ComposeProfile, client *http.Client, approved composeCatalogManifest,
	raw []byte, execute, authorizedBefore bool, authorize operationGate,
) (string, bool, *ComposeDeploymentEvidence, error) {
	plan := *approved.Uninstall
	snapshot := func(ctx context.Context) (composeUninstallPlan, error) {
		return readComposeUninstall(ctx, client, approved.Resolved, approved.Target.LoopbackPort, raw, plan.RetainedVolumes, !execute && authorizedBefore)
	}
	current, err := snapshot(ctx)
	if err != nil {
		return "", false, nil, operationError("inventory", err)
	}
	wrote := false
	if execute {
		targets, entries, catalogErr := composeCatalogEntries(ctx, cfg)
		target, found := targets.matchApproval(approved.Target, approved.Resolved.EngineSHA256)
		if !found || authorize == nil || !plan.same(current) {
			return "", false, nil, operationError("plan", errors.Join(ErrConflict, catalogErr))
		}
		entry := entries[target.key()]
		remove := func(path string, item composeUninstallObject, kind string) error {
			if err := profile.verifyEngine(ctx, client); err != nil {
				return operationError("engine", err)
			}
			if err := checkComposeUninstallGateways(ctx, entry, approved.Target.LoopbackPort); err != nil {
				return operationError("gateway", err)
			}
			if err := authorize(ctx); err != nil {
				return operationError("authorization", err)
			}
			next, err := snapshot(ctx)
			if err != nil {
				return operationError("inventory", err)
			}
			if !current.same(next) || kind == "networks" && len(next.Containers) != 0 {
				return operationError("inventory", ErrConflict)
			}
			wrote = true
			if err := deleteComposeUninstallObject(ctx, client, path); err != nil {
				return operationError("engine_write", err)
			}
			if kind == "containers" {
				current.Containers = slices.DeleteFunc(slices.Clone(current.Containers), func(c composeUninstallObject) bool { return c == item })
			} else {
				current.Networks = slices.DeleteFunc(slices.Clone(current.Networks), func(n composeUninstallObject) bool { return n == item })
			}
			return nil
		}
		for _, item := range plan.Containers {
			if err := remove("/containers/"+item.ID+"?force=false&v=false", item, "containers"); err != nil {
				return "", wrote, nil, err
			}
		}
		for _, item := range plan.Networks {
			if err := remove("/networks/"+item.ID+"?force=false", item, "networks"); err != nil {
				return "", wrote, nil, err
			}
		}
		current, err = snapshot(ctx)
		if err != nil {
			return "", wrote, nil, operationError("readback", err)
		}
	}
	if !current.empty() || !slices.Equal(current.RetainedVolumes, plan.RetainedVolumes) ||
		!slices.Equal(current.ExternalNetworks, plan.ExternalNetworks) {
		return "", wrote, nil, operationError("readback", ErrConflict)
	}
	if err := verifyComposeUninstallAbsence(ctx, client, plan); err != nil {
		return "", wrote, nil, operationError("readback", err)
	}
	if err := profile.verifyEngine(ctx, client); err != nil {
		return "", wrote, nil, operationError("engine", err)
	}
	return composeUninstalled, wrote, &ComposeDeploymentEvidence{
		Configuration: approved.Resolved.ConfigSHA256, Services: []ComposeInstanceEvidence{}, Uninstall: &plan,
	}, nil
}

func deleteComposeUninstallObject(ctx context.Context, client *http.Client, path string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodDelete, "http://docker"+path, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	err = response.Body.Close()
	if response.StatusCode != http.StatusNoContent && response.StatusCode != http.StatusOK && response.StatusCode != http.StatusNotFound {
		return errors.Join(ErrConflict, err)
	}
	return err
}

func verifyComposeUninstallAbsence(ctx context.Context, client *http.Client, plan composeUninstallPlan) error {
	for path, values := range map[string][]composeUninstallObject{"/containers/": plan.Containers, "/networks/": plan.Networks} {
		for _, item := range values {
			target := path + url.PathEscape(item.ID)
			if path == "/containers/" {
				target += "/json"
			}
			var body json.RawMessage
			if err := dockerGet(ctx, client, "http://docker", target, "", &body); !errors.Is(err, errDockerAbsent) {
				return errors.Join(ErrConflict, err)
			}
		}
	}
	return nil
}
