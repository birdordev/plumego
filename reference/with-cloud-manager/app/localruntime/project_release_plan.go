package localruntime

import (
	"encoding/json"
	"strings"

	"with-cloud-manager/app/delivery"
)

type projectReleaseManifest struct {
	Target           projectReleaseTarget `json:"target"`
	IntentSHA        string               `json:"intent_sha256"`
	PreviousState    string               `json:"previous_state"`
	PreviousFragment string               `json:"previous_fragment_sha256,omitempty"`
	PreviousStartup  string               `json:"previous_startup,omitempty"`
}

func (p OperationPlan) projectReleaseBound() bool {
	return p.Kind == projectReleaseKind && p.Manifest != ""
}

func (p OperationPlan) projectReleaseManifest() (projectReleaseManifest, bool) {
	var m projectReleaseManifest
	if !p.projectReleaseBound() || len(p.Manifest) > 4096 || json.Unmarshal([]byte(p.Manifest), &m) != nil ||
		!m.Target.valid() || m.Target.Name != p.Target || m.Target.Version != p.Version || m.Target.Action != p.Action ||
		p.ArtifactSHA256 != m.Target.ArtifactSHA256 || !validSHA(p.BaselineSHA256) || !validSHA(m.IntentSHA) ||
		p.SHA256 != p.projectReleaseFingerprint() {
		return m, false
	}
	if !validProjectReleaseBaseline(m) {
		return m, false
	}
	canonical, err := json.Marshal(m)
	return m, err == nil && string(canonical) == p.Manifest
}

func validProjectReleaseBaseline(m projectReleaseManifest) bool {
	if !delivery.ServiceStartupAction(m.Target.Action) && m.PreviousStartup != "" {
		return false
	}
	if delivery.ProjectServiceAction(m.Target.Action) {
		return m.PreviousFragment == m.Target.FragmentSHA256 && delivery.ProjectServiceEligible(m.Target.Action, m.PreviousState, m.PreviousStartup)
	}
	switch m.PreviousState {
	case "absent":
		return m.PreviousFragment == "" && m.Target.Action == "deploy"
	case "active", "inactive", "failed":
		return validSHA(m.PreviousFragment) && m.PreviousFragment != m.Target.FragmentSHA256
	default:
		return false
	}
}

func (p OperationPlan) projectReleaseFingerprint() string {
	return digest([]byte(strings.Join([]string{"native-project-console-v1", p.Target, p.Version, p.Action,
		p.ArtifactSHA256, p.BaselineSHA256, p.Manifest}, "\x00")))
}
