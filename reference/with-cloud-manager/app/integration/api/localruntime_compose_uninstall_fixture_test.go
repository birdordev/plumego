package apitest

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"with-cloud-manager/app/localruntime"
)

func composeUninstallApprovalFixture(t *testing.T, plan localruntime.OperationPlan) localruntime.OperationPlan {
	t.Helper()
	if path := os.Getenv("CMP_UNINSTALL_PLAN"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &plan); err != nil {
			t.Fatal(err)
		}
		return plan
	}
	const action = "uninstall"
	container, network, volume := strings.Repeat("2", 64), strings.Repeat("3", 64), strings.Repeat("4", 64)
	baseline := composeFixtureDigest("compose-uninstall-v1\x00web\x00" + container +
		"\x00\x00catalog-site_default\x00" + network + "\x00\x00\x00site-data\x00" + volume + "\x00")
	plan.Action, plan.BaselineSHA256 = action, baseline
	var payload struct{ Target json.RawMessage }
	if err := json.Unmarshal([]byte(plan.Manifest), &payload); err != nil {
		t.Fatal(err)
	}
	target := strings.Replace(string(payload.Target), `"action":"install"`, `"action":"uninstall"`, 1)
	engine := strings.Repeat("c", 64)
	resolved := localruntime.ComposePlan{Project: plan.Target, Version: plan.Version, Action: action, Services: []string{"web"},
		EngineSHA256: engine, ConfigSHA256: plan.ArtifactSHA256}
	resolved.PlanSHA256 = composeFixtureDigest(workspaceJSON(t, resolved))
	plan.Manifest = `{"target":` + target + `,"resolved":` + workspaceJSON(t, resolved) +
		`,"instances_sha256":"` + baseline + `","current_config_sha256":"` + plan.ArtifactSHA256 + `","dependencies_sha256":"` + baseline +
		`","images":[{"service":"web","reference":"registry.example.test/site@sha256:` + engine + `"}],` +
		`"uninstall":{"containers":[{"name":"web","id":"` + container + `"}],"networks":[{"name":"catalog-site_default","id":"` + network +
		`"}],"retained_volumes":[{"name":"site-data","id":"` + volume + `"}]}}`
	plan.SHA256 = composeFixturePlanDigest(plan)
	return plan
}
