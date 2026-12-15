package localruntime

import (
	"encoding/json"
	"strings"

	"with-cloud-manager/app/delivery"
)

type projectReleaseManifest struct {
	Target           projectReleaseTarget          `json:"target"`
	IntentSHA        string                        `json:"intent_sha256"`
	PreviousState    string                        `json:"previous_state"`
	PreviousFragment string                        `json:"previous_fragment_sha256,omitempty"`
	PreviousStartup  string                        `json:"previous_startup,omitempty"`
	Edit             *projectReleaseLimitEdit      `json:"limit_edit,omitempty"`
	Registration     *projectRegistrationManifest  `json:"registration,omitempty"`
	DataSeed         *delivery.ProjectDataSeedPlan `json:"data_seed,omitempty"`
	DataRestore      *projectDataRestoreManifest   `json:"data_restore,omitempty"`
	DataReclaim      *projectDataReclaimManifest   `json:"data_reclaim,omitempty"`
	DataBackup       *projectDataBackupManifest    `json:"data_backup,omitempty"`
}

type projectReleaseLimitEdit struct {
	Limits         delivery.ProjectResourceLimits `json:"limits"`
	ArtifactSHA256 string                         `json:"artifact_sha256"`
	FragmentSHA256 string                         `json:"fragment_sha256"`
}

func (p OperationPlan) projectReleaseBound() bool {
	return p.Kind == projectReleaseKind && p.Manifest != ""
}

func (p OperationPlan) projectReleaseManifest() (projectReleaseManifest, bool) {
	var m projectReleaseManifest
	if !p.projectReleaseBound() || len(p.Manifest) > 4096 || json.Unmarshal([]byte(p.Manifest), &m) != nil ||
		!m.Target.valid() || m.Target.Action != p.Action ||
		!validSHA(p.BaselineSHA256) || !validSHA(m.IntentSHA) ||
		p.SHA256 != p.projectReleaseFingerprint() {
		return m, false
	}
	if (p.Action == delivery.ProjectDataBackup) != (m.DataBackup != nil) ||
		(p.Action == delivery.ProjectDataReclaim) != (m.DataReclaim != nil) ||
		(p.Action == delivery.ProjectDataRestore) != (m.DataRestore != nil) ||
		(p.Action == delivery.ProjectDataSeed) != (m.DataSeed != nil) {
		return m, false
	}
	if p.Action == projectRegistrationAction {
		return m, m.validRegistration(p) && canonicalProjectReleaseManifest(m, p.Manifest)
	}
	if m.Registration != nil || m.Target.Name != p.Target || m.Target.Version != p.Version {
		return m, false
	}
	if m.DataBackup != nil {
		if m.Edit != nil || !m.DataBackup.valid() {
			return m, false
		}
		expected := delivery.ProjectDataBackupIntent(m.Target.ProjectReleaseDescriptor, m.Target.DataBackup, m.DataBackup.TreeSHA, m.DataBackup.Snapshot)
		if expected.BaselineSHA256 != p.BaselineSHA256 || expected.SHA256 != m.IntentSHA {
			return m, false
		}
	}
	if m.DataReclaim != nil && (!m.DataReclaim.matches(m.Target) ||
		m.DataReclaim.Plan.SHA256 != m.IntentSHA || m.IntentSHA != p.BaselineSHA256) {
		return m, false
	}
	if m.DataSeed != nil && (!m.DataSeed.Valid() || m.DataSeed.Original != m.Target.Name || m.DataSeed.HostSHA != m.Target.HostSHA256 ||
		m.DataSeed.PolicySHA != m.Target.SeedSHA || !strings.HasPrefix(m.DataSeed.Project, m.Target.SeedPrefix) ||
		m.DataSeed.SHA256 != m.IntentSHA || m.IntentSHA != p.BaselineSHA256) {
		return m, false
	}
	if m.DataRestore != nil && (!m.DataRestore.matches(m.Target) ||
		m.DataRestore.Plan.SHA256 != m.IntentSHA || m.IntentSHA != p.BaselineSHA256) {
		return m, false
	}
	if p.Action == delivery.ProjectReclaim {
		expected := delivery.ProjectReclaimIntent(m.Target.ProjectReleaseDescriptor, m.Target.Reclaim)
		if expected.BaselineSHA256 != p.BaselineSHA256 || expected.SHA256 != m.IntentSHA {
			return m, false
		}
	}
	artifact := m.Target.ArtifactSHA256
	if m.Edit != nil {
		if p.Action != "deploy" || !m.Target.EditableLimits.Allows(m.Edit.Limits) ||
			!validSHA(m.Edit.ArtifactSHA256) || !validSHA(m.Edit.FragmentSHA256) {
			return m, false
		}
		artifact = m.Edit.ArtifactSHA256
	}
	if artifact != p.ArtifactSHA256 {
		return m, false
	}
	if !validProjectReleaseBaseline(m) {
		return m, false
	}
	return m, canonicalProjectReleaseManifest(m, p.Manifest)
}

func canonicalProjectReleaseManifest(m projectReleaseManifest, raw string) bool {
	canonical, err := json.Marshal(m)
	return err == nil && string(canonical) == raw
}

func validProjectReleaseBaseline(m projectReleaseManifest) bool {
	if m.Target.Action == delivery.ProjectReclaim || m.Target.Action == delivery.ProjectDataBackup || m.Target.Action == delivery.ProjectDataReclaim || m.Target.Action == delivery.ProjectDataRestore || m.Target.Action == delivery.ProjectDataSeed {
		return m.Edit == nil && m.PreviousState == "retired" && m.PreviousFragment == "" && m.PreviousStartup == ""
	}
	if m.Target.Action == delivery.ProjectRetire {
		return m.Edit == nil && (m.PreviousState == "absent" && m.PreviousFragment == "" && m.PreviousStartup == "" ||
			m.PreviousState == "inactive" && m.PreviousStartup == "disabled" && m.PreviousFragment == m.Target.FragmentSHA256)
	}
	if !delivery.ServiceStartupAction(m.Target.Action) && m.PreviousStartup != "" {
		return false
	}
	if delivery.ProjectServiceAction(m.Target.Action) {
		return m.PreviousFragment == m.Target.FragmentSHA256 && delivery.ProjectServiceEligible(m.Target.Action, m.PreviousState, m.PreviousStartup)
	}
	fragment := m.Target.FragmentSHA256
	if m.Edit != nil {
		fragment = m.Edit.FragmentSHA256
	}
	switch m.PreviousState {
	case "absent":
		return m.PreviousFragment == "" && m.Target.Action == "deploy"
	case "active", "inactive", "failed":
		return validSHA(m.PreviousFragment) && m.PreviousFragment != fragment
	default:
		return false
	}
}

func (p OperationPlan) projectReleaseFingerprint() string {
	return digest([]byte(strings.Join([]string{"native-project-console-v1", p.Target, p.Version, p.Action,
		p.ArtifactSHA256, p.BaselineSHA256, p.Manifest}, "\x00")))
}
