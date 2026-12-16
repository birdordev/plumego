package localruntime

import (
	"encoding/json"
	"slices"
	"strings"

	"with-cloud-manager/app/delivery"
)

type composeCatalogImage struct {
	Service   string `json:"service"`
	Reference string `json:"reference"`
}

type composeCatalogManifest struct {
	ReadinessVersion string                `json:"readiness_version,omitempty"`
	Target           composeCatalogTarget  `json:"target"`
	Resolved         ComposePlan           `json:"resolved"`
	InstancesSHA     string                `json:"instances_sha256"`
	CurrentConfigSHA string                `json:"current_config_sha256,omitempty"`
	DependenciesSHA  string                `json:"dependencies_sha256"`
	Images           []composeCatalogImage `json:"images"`
	ExternalVolumes  []string              `json:"external_volumes,omitempty"`
	PullImages       []string              `json:"pull_images,omitempty"`
	Diff             *composeConfigDiff    `json:"config_diff,omitempty"`
	Edit             *composeEdit          `json:"configuration_edit,omitempty"`
	Uninstall        *composeUninstallPlan `json:"uninstall,omitempty"`
}

func (p OperationPlan) composeCatalogBound() bool {
	return (p.Kind == "compose" || p.Kind == composeVolumeKind) && p.Manifest != ""
}

func (p OperationPlan) composeCatalogManifest() (composeCatalogManifest, bool) {
	var m composeCatalogManifest
	if p.Kind != "compose" || len(p.Manifest) > 8<<10 || json.Unmarshal([]byte(p.Manifest), &m) != nil ||
		!m.Target.valid() || m.Target.Volume != "" || m.Target.Project != p.Target || m.Target.Version != p.Version || m.Target.Action != p.Action ||
		m.Resolved.Project != p.Target || m.Resolved.Version != p.Version || m.Resolved.Action != p.Action ||
		normalizedComposeRuntime(m.Resolved.Runtime) != m.Target.Runtime || !validSHA(m.Resolved.EngineSHA256) ||
		m.Target.EngineSHA256 != "" && m.Target.EngineSHA256 != m.Resolved.EngineSHA256 ||
		!validSHA(m.Resolved.ConfigSHA256) || !validSHA(m.InstancesSHA) || !validSHA(m.DependenciesSHA) ||
		!validSHA(p.BaselineSHA256) || m.Resolved.ArtifactDigest() != p.ArtifactSHA256 ||
		!validComposeCatalogState(p.Action, m.Resolved.ConfigSHA256, m.CurrentConfigSHA) ||
		!validComposeCatalogResources(m) || !m.Diff.valid(p.Action, m.CurrentConfigSHA) || !m.validEdit() ||
		!m.validUninstall(p.BaselineSHA256) {
		return m, false
	}
	if v := m.ReadinessVersion; v != "" && (m.Diff == nil || m.Target.Template != "web" && m.Target.Template != "web-postgres" ||
		!delivery.ValidComposeReadinessVersion(v) || !delivery.IsComposeRevision(p.Version) && v != p.Version || !slices.Contains(m.Resolved.Services, "web")) {
		return m, false
	}
	resolved := m.Resolved
	resolved.PlanSHA256 = ""
	raw, err := json.Marshal(resolved)
	if err != nil || digest(raw) != m.Resolved.PlanSHA256 {
		return m, false
	}
	canonical, err := json.Marshal(m)
	return m, err == nil && string(canonical) == p.Manifest && p.SHA256 == p.composeCatalogFingerprint()
}

func (p OperationPlan) composeCatalogFingerprint() string {
	return digest([]byte(strings.Join([]string{"site-compose-catalog-v1", p.Target, p.Version, p.Action,
		p.ArtifactSHA256, p.BaselineSHA256, p.Manifest}, "\x00")))
}

func validComposeCatalogState(action, candidate, current string) bool {
	if action == "install" {
		return current == ""
	}
	if !validSHA(current) {
		return false
	}
	switch action {
	case "start", "stop", composeUninstallAction:
		return candidate == current
	case "rollback":
		return candidate != current
	default:
		return action == "recreate"
	}
}

func (m composeCatalogManifest) validUninstall(baseline string) bool {
	if m.Uninstall == nil {
		return m.Target.Action != composeUninstallAction
	}
	u := m.Uninstall
	return m.Target.Action == composeUninstallAction && m.Diff == nil && m.Edit == nil &&
		len(m.PullImages)+len(m.ExternalVolumes) == 0 && u.valid(m.Resolved.Services) &&
		baseline == u.baseline() && m.InstancesSHA == baseline && m.DependenciesSHA == baseline
}

func validComposeCatalogResources(m composeCatalogManifest) bool {
	services := m.Resolved.Services
	if len(services) == 0 || len(services) > 3 || len(m.Images) != len(services) ||
		len(m.ExternalVolumes) > 4 || !slices.IsSorted(services) || !slices.IsSorted(m.ExternalVolumes) ||
		len(m.PullImages) > len(services) || len(m.PullImages) != 0 && !composeActionMayPull(m.Target.Action) {
		return false
	}
	pending := m.PullImages
	for i, name := range services {
		img := m.Images[i]
		if !validLabel.MatchString(name) || i > 0 && name == services[i-1] ||
			img.Service != name || !delivery.ValidPinnedImage(img.Reference) {
			return false
		}
		if len(pending) != 0 && pending[0] == name {
			if registryAuthority(img.Reference) == "" {
				return false
			}
			pending = pending[1:]
		}
	}
	for i, volume := range m.ExternalVolumes {
		if !validAssetID.MatchString(volume) || i > 0 && volume == m.ExternalVolumes[i-1] {
			return false
		}
	}
	return len(pending) == 0
}

func normalizedComposeRuntime(runtime string) string {
	if runtime == "" {
		return "docker"
	}
	return runtime
}
