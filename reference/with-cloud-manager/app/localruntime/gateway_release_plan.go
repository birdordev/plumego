package localruntime

import (
	"encoding/json"
	"strings"

	"with-cloud-manager/app/delivery"
)

const gatewayReleaseNotDispatched = "gateway_release_not_dispatched"
const gatewayReleaseReverted = "gateway_release_reverted"

type gatewayReleaseManifest struct {
	Target         gatewayReleaseTarget            `json:"target"`
	Changes        []delivery.GatewayReleaseChange `json:"changes"`
	ProjectOrigins []delivery.GatewayProjectOrigin `json:"project_origins,omitempty"`
}

func (p OperationPlan) gatewayReleaseBound() bool {
	return p.Kind == "site-gateway" && p.Action == "apply" && p.Manifest != ""
}

func (p OperationPlan) gatewayReleaseManifest() (gatewayReleaseManifest, bool) {
	var m gatewayReleaseManifest
	if !p.gatewayReleaseBound() || len(p.Manifest) > 12<<10 || json.Unmarshal([]byte(p.Manifest), &m) != nil ||
		!m.Target.valid() || m.Target.Name != p.Target || m.Target.Version != p.Version || m.Target.Generation != p.ArtifactSHA256 ||
		!validSHA(p.BaselineSHA256) || !delivery.ValidGatewayReleaseChanges(m.Changes) || !delivery.ValidGatewayProjectOrigins(m.ProjectOrigins) || p.SHA256 != p.gatewayReleaseFingerprint() {
		return m, false
	}
	canonical, err := json.Marshal(m)
	return m, err == nil && string(canonical) == p.Manifest
}

func (p OperationPlan) gatewayProjectCutoverBound() bool {
	m, valid := p.gatewayReleaseManifest()
	return valid && len(m.ProjectOrigins) != 0
}

func (p OperationPlan) gatewayReleaseFingerprint() string {
	return digest([]byte(strings.Join([]string{"gateway-release-v1", p.Target, p.Version, p.Action,
		p.ArtifactSHA256, p.BaselineSHA256, p.Manifest}, "\x00")))
}
