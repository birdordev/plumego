package cloudtest

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"testing"

	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceCloudManagerLaunchNetworkRollback(t *testing.T) {
	baseline, candidate := os.Getenv("CLOUD_MANAGER_TEST_LAUNCH_ROLLOUT_BASELINE"), os.Getenv("CLOUD_MANAGER_TEST_LAUNCH_ROLLOUT_CANDIDATE")
	if baseline == "" && candidate == "" {
		t.Skip("provide baseline and candidate binaries for the instance launch network rollout drill")
	}
	baseInfo, baseErr := os.Stat(baseline)
	candidateInfo, candidateErr := os.Stat(candidate)
	if baseErr != nil || candidateErr != nil || os.SameFile(baseInfo, candidateInfo) || runtime.GOOS != "linux" {
		t.Fatalf("launch rollout requires distinct Linux binaries: baseline=%v candidate=%v os=%s", baseErr, candidateErr, runtime.GOOS)
	}
	for _, target := range priorityRolloutTargets() {
		for _, kind := range []provider.Kind{provider.Subnet, provider.SecurityGroup} {
			t.Run(target.provider+"/"+string(kind), func(t *testing.T) {
				exerciseLaunchNetworkRollback(t, baseline, candidate, target, kind)
			})
		}
	}
}

func exerciseLaunchNetworkRollback(t *testing.T, baseline, candidate string, target rolloutPowerTarget, kind provider.Kind) {
	t.Helper()
	primary, _, _ := newPITRClusters(t)
	db := primary.start(t)
	rolloutMigrate(t, baseline, primary.dsn())
	fixture := seedLaunchRollout(t, db, target)
	old := startRolloutAPI(t, baseline, primary.dsn(), rolloutAddress(t))
	old.waitProbe(t, "/readyz", http.StatusOK)
	admin, reviewer := old, old
	admin.credential, reviewer.credential = rolloutAuditToken, managementReviewerToken
	const catalog = rolloutProject + "/service-catalog"
	const instances = rolloutProject + "/instances"
	const launch = catalog + "/approved-template/launch"
	input := operations.CreateInput{Account: target.provider, Region: target.region, InstanceSpec: fixture.spec}
	template := operations.CatalogCreate{ID: "approved-template", CatalogSpec: operations.CatalogSpec{Title: "Approved fixture", Account: input.Account,
		Region: input.Region, ImageID: input.ImageID, Size: input.Size, NetworkID: input.NetworkID, SecurityGroup: input.SecurityGroup}}
	submit := func(api rolloutAPI, path, key string, body any, want int) operations.Operation {
		t.Helper()
		return decodeRollout[operations.Operation](t, api, http.MethodPost, path, key, launchRolloutJSON(t, body), want)
	}
	approve := func(api rolloutAPI, op operations.Operation, want int) {
		t.Helper()
		submit(api, rolloutProject+"/operations/"+op.ID+"/approval", "", operations.Approval{Decision: "approve"}, want)
	}
	submit(admin, catalog, "", template, http.StatusCreated)
	queued := submit(old, instances, "queued-before-migration", input, http.StatusAccepted)
	approve(reviewer, queued, http.StatusOK)
	assetQuery := (url.Values{"account": {target.provider}, "region": {target.region}}).Encode()
	dependencyID := input.NetworkID
	if kind == provider.SecurityGroup {
		dependencyID = input.SecurityGroup
	}
	policyPath := rolloutProject + "/assets/network-resources/" + string(kind) + "/" + dependencyID + "/management?" + assetQuery
	policy := decodeRollout[inventory.ManagementMode](t, admin, http.MethodGet, policyPath, "", nil, http.StatusOK)
	policyInput := inventory.ManagementModeInput{Mode: "external", OwnershipRevision: policy.OwnershipRevision}
	takeoverRolloutResponse[inventory.ManagementMode](t, admin, http.MethodPut, policyPath, 0, policyInput, http.StatusOK)
	launchRequest := operations.CatalogLaunch{Version: 1, Name: input.Name}
	pending := submit(old, launch, "pending-before-migration", launchRequest, http.StatusAccepted)
	if pending.Status != "awaiting_approval" || pending.CatalogTemplate != template.ID {
		t.Fatalf("invalid baseline catalog receipt: %+v", pending)
	}

	next := startRolloutAPI(t, candidate, primary.dsn(), rolloutAddress(t))
	next.waitProbe(t, "/readyz", http.StatusServiceUnavailable)
	rolloutMigrateWithReads(t, admin, candidate, primary.dsn(), policyPath)
	next.waitProbe(t, "/readyz", http.StatusOK)
	old.waitProbe(t, "/readyz", http.StatusOK)
	submit(old, instances, "rejected-while-mixed", input, http.StatusServiceUnavailable)
	approve(reviewer, pending, http.StatusServiceUnavailable)
	next.stop()
	rolledBack := startRolloutAPI(t, baseline, primary.dsn(), next.address)
	rolledBack.waitProbe(t, "/readyz", http.StatusOK)
	rollbackAdmin := rolledBack
	rollbackAdmin.credential = rolloutAuditToken
	policyInput.Mode = "observe"
	takeoverRolloutResponse[inventory.ManagementMode](t, rollbackAdmin, http.MethodPut, policyPath, 1, policyInput, http.StatusServiceUnavailable)
	submit(rolledBack, instances, "rejected-after-rollback", input, http.StatusServiceUnavailable)
	submit(rolledBack, launch, "rejected-catalog", launchRequest, http.StatusServiceUnavailable)
	template.ID = "rejected-template"
	submit(rollbackAdmin, catalog, "", template, http.StatusServiceUnavailable)
	if got := submit(rolledBack, launch, "pending-before-migration", launchRequest, http.StatusAccepted); got.ID != pending.ID || got.Status != pending.Status {
		t.Fatalf("legacy receipt changed after rollout: %+v", got)
	}
	var intact bool
	if err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*)=2 FROM cmp_instance_operations)
		AND (SELECT count(*)=1 FROM cmp_instance_catalog_items)
		AND NOT EXISTS (SELECT FROM cmp_instance_operation_approvals WHERE operation_id=$1)`, pending.ID).Scan(&intact); err != nil || !intact {
		t.Fatalf("refused legacy transaction left state: %t %v", intact, err)
	}
	verifyLaunchWorkerRollback(t, db, baseline, candidate, primary.dsn(), target, fixture, queued.ID)
}

func launchRolloutJSON(t *testing.T, body any) []byte {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
