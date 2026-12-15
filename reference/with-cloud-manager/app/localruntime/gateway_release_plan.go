package localruntime

import (
	"encoding/json"
	"strings"

	"with-cloud-manager/app/delivery"
)

const gatewayReleaseNotDispatched = "gateway_release_not_dispatched"
const gatewayReleaseReverted = "gateway_release_reverted"
const maxGatewayReleaseManifest = 24 << 10

type gatewayReleaseManifest struct {
	Target         gatewayReleaseTarget            `json:"target"`
	Changes        []delivery.GatewayReleaseChange `json:"changes"`
	ProjectOrigins []delivery.GatewayProjectOrigin `json:"project_origins,omitempty"`
}

func (p OperationPlan) gatewayReleaseBound() bool {
	return p.Kind == "site-gateway" && (p.Action == "apply" || p.Action == "adopt") && p.Manifest != ""
}

func (p OperationPlan) gatewayReleaseManifest() (gatewayReleaseManifest, bool) {
	var m gatewayReleaseManifest
	if !p.gatewayReleaseBound() || len(p.Manifest) > maxGatewayReleaseManifest || json.Unmarshal([]byte(p.Manifest), &m) != nil ||
		!m.Target.valid() || m.Target.Name != p.Target || m.Target.Version != p.Version || m.Target.Generation != p.ArtifactSHA256 ||
		!validSHA(p.BaselineSHA256) || !delivery.ValidGatewayReleaseChanges(m.Changes) || !delivery.ValidGatewayProjectOrigins(m.ProjectOrigins) || p.SHA256 != p.gatewayReleaseFingerprint() {
		return m, false
	}
	adopting := p.Action == "adopt"
	if adopting != (m.Changes[0].Action == "adopt") || adopting && len(m.ProjectOrigins) != 0 {
		return m, false
	}
	canonical, err := json.Marshal(m)
	return m, err == nil && string(canonical) == p.Manifest
}

func (p *OperationPlan) setGatewayReleaseManifest(m gatewayReleaseManifest) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	p.Manifest = string(raw)
	p.SHA256 = p.gatewayReleaseFingerprint()
	return nil
}

func matchApprovedGatewayRelease(approved OperationPlan, manifest gatewayReleaseManifest, fresh OperationPlan) (bool, error) {
	if approved.Action == "apply" && manifest.Changes[0].Diff == nil {
		// 已审批的旧版本按原契约核对域名及网关版本绑定。
		snapshot, valid := fresh.gatewayReleaseManifest()
		if !valid {
			return false, ErrInvalid
		}
		for i := range snapshot.Changes {
			snapshot.Changes[i].Diff = nil
		}
		if err := fresh.setGatewayReleaseManifest(snapshot); err != nil {
			return false, err
		}
	}
	return approved == fresh, nil
}

func (p OperationPlan) gatewayProjectCutoverBound() bool {
	m, valid := p.gatewayReleaseManifest()
	return valid && len(m.ProjectOrigins) != 0
}

func (p OperationPlan) gatewayReleaseFingerprint() string {
	return digest([]byte(strings.Join([]string{"gateway-release-v1", p.Target, p.Version, p.Action,
		p.ArtifactSHA256, p.BaselineSHA256, p.Manifest}, "\x00")))
}
