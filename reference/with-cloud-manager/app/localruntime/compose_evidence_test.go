package localruntime

import (
	"encoding/json"
	"strings"
	"testing"

	"with-cloud-manager/app/delivery"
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
	if result.valid(plan, composeVersionMismatch) {
		t.Fatal("accepted version failure without approved probe")
	}
	plan.ReadinessVersion = "v2"
	if !result.valid(plan, composeVersionMismatch) {
		t.Fatal("healthy engine evidence for version failure rejected")
	}
	result.Services[0].Health = "unknown"
	if result.valid(plan, composeVersionMismatch) {
		t.Fatal("uncertain health accepted as a confirmed version failure")
	}
	result.Services[0].Health = "unhealthy"
	if !result.valid(plan, composeDeploymentFailed) {
		t.Fatal("failed deployment evidence was rejected")
	}
	result.Services[0].Health = "starting"
	if result.valid(plan, composeDeploymentFailed) {
		t.Fatal("a starting container was treated as confirmed deployment failure")
	}
}

func TestComposeEvidenceChecksResourceSettings(t *testing.T) {
	requested := delivery.ComposeServiceTuning{CPUMillis: 500, MemoryMiB: 128, Restart: "on-failure"}
	var inspected composeContainerInspection
	inspected.HostConfig.NanoCpus = 500_000_000
	inspected.HostConfig.Memory = 128 << 20
	inspected.HostConfig.RestartPolicy.Name = "on-failure"
	if !inspected.matchesTuning(requested) {
		t.Fatal("the exact runtime settings should pass")
	}
	podman := inspected
	podman.HostConfig.NanoCpus, podman.HostConfig.CpuPeriod, podman.HostConfig.CpuQuota = 0, 100_000, 50_000
	if !podman.matchesTuning(requested) {
		t.Fatal("the equivalent CPU quota should pass")
	}
	lowerMemory := inspected
	lowerMemory.HostConfig.Memory--
	if lowerMemory.matchesTuning(requested) {
		t.Fatal("a different memory limit should fail")
	}
	wrongRestart := inspected
	wrongRestart.HostConfig.RestartPolicy.Name = "always"
	if wrongRestart.matchesTuning(requested) {
		t.Fatal("a different restart policy should fail")
	}
	podman.HostConfig.CpuQuota++
	if podman.matchesTuning(requested) {
		t.Fatal("a different CPU quota should fail")
	}
	requested.Restart = "no"
	inspected.HostConfig.RestartPolicy.Name = ""
	if !inspected.matchesTuning(requested) {
		t.Fatal("an engine reporting no restart policy should pass")
	}
}
