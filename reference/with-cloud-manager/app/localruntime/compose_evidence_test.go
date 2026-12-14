package localruntime

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestComposeEvidenceChecksConfigImageIdentityAndTerminalState(t *testing.T) {
	config, container, image := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	raw, err := json.Marshal([]composeInstanceIdentity{{container, "web"}})
	if err != nil {
		t.Fatal(err)
	}
	plan := composeCatalogManifest{
		Target: composeCatalogTarget{Action: "start"}, Resolved: ComposePlan{ConfigSHA256: config}, InstancesSHA: digest(raw),
		Images: []composeCatalogImage{{Service: "web"}},
	}
	actual := ComposeInstanceEvidence{Service: "web", ContainerID: container, ImageID: image, State: "running", Health: "healthy"}
	result := ComposeDeploymentEvidence{Configuration: config, Services: []ComposeInstanceEvidence{actual}}
	if !result.valid(plan, "running") {
		t.Fatal("approved healthy instances were rejected")
	}
	for _, tc := range []struct {
		name    string
		altered ComposeInstanceEvidence
	}{
		{"replaced instance", ComposeInstanceEvidence{"web", image, image, "running", "healthy"}},
		{"wrong service", ComposeInstanceEvidence{"db", container, image, "running", "healthy"}},
		{"unverified image", ComposeInstanceEvidence{"web", container, "", "running", "healthy"}},
		{"unhealthy", ComposeInstanceEvidence{"web", container, image, "running", "unhealthy"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result.Services[0] = tc.altered
			if result.valid(plan, "running") {
				t.Fatal("accepted evidence that did not establish the approved runtime state")
			}
		})
	}
	result.Services[0] = actual
	result.Configuration = image
	if result.valid(plan, "running") {
		t.Fatal("accepted evidence for another configuration")
	}
	result.Configuration = config
	plan.Target.Action = "recreate"
	result.Services[0].Health = "unhealthy"
	if !result.valid(plan, composeDeploymentFailed) {
		t.Fatal("failed deployment evidence was rejected")
	}
	result.Services[0].Health = "starting"
	if result.valid(plan, composeDeploymentFailed) {
		t.Fatal("a starting container was treated as confirmed deployment failure")
	}
}
