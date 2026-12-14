package localruntime

import (
	"strings"
	"testing"
)

func TestComposeUninstallEvidenceMustMatchAllApprovedObjects(t *testing.T) {
	plan := composeUninstallPlan{
		Containers:       []composeUninstallObject{{"web", strings.Repeat("a", 64)}},
		Networks:         []composeUninstallObject{{"site_default", strings.Repeat("b", 64)}},
		ExternalNetworks: []composeUninstallObject{{"shared", strings.Repeat("c", 64)}},
		RetainedVolumes:  []composeUninstallObject{{"site_data", strings.Repeat("d", 64)}},
	}
	m := composeCatalogManifest{Uninstall: &plan, Resolved: ComposePlan{ConfigSHA256: strings.Repeat("e", 64)}}
	observed := ComposeDeploymentEvidence{Configuration: m.Resolved.ConfigSHA256, Services: []ComposeInstanceEvidence{}, Uninstall: &plan}
	if !observed.valid(m, composeUninstalled) {
		t.Fatal("exact readback was rejected")
	}
	if observed.valid(m, "stopped") {
		t.Fatal("a stopped deployment was accepted as uninstalled")
	}
	other := plan
	other.RetainedVolumes = nil
	changed := observed
	changed.Uninstall = &other
	if changed.valid(m, composeUninstalled) {
		t.Fatal("receipt without data preservation was accepted")
	}
	if (OperationReceipt{Compose: &observed}).same(OperationReceipt{Compose: &changed}) {
		t.Fatal("changed removal evidence was accepted as a replay")
	}
}
