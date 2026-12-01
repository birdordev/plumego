package cloudtest

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"testing"

	"with-cloud-manager/internal/inventory"
)

func TestAcceptanceCloudManagerTakeoverRolloutAndRollback(t *testing.T) {
	baseline := os.Getenv("CLOUD_MANAGER_TEST_TAKEOVER_ROLLOUT_BASELINE")
	candidate := os.Getenv("CLOUD_MANAGER_TEST_TAKEOVER_ROLLOUT_CANDIDATE")
	if baseline == "" && candidate == "" {
		t.Skip("provide baseline and candidate cloud-manager binaries for the takeover rollout drill")
	}
	baseInfo, baseErr := os.Stat(baseline)
	candidateInfo, candidateErr := os.Stat(candidate)
	if baseErr != nil || candidateErr != nil || os.SameFile(baseInfo, candidateInfo) {
		t.Fatalf("takeover rollout requires distinct binaries: baseline=%v candidate=%v", baseErr, candidateErr)
	}
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			exerciseTakeoverRollout(t, baseline, candidate, target)
		})
	}
}

type takeoverRolloutPolicy struct {
	asset, path, table   string
	restricted, expanded inventory.PowerManagementInput
}

func exerciseTakeoverRollout(t *testing.T, baseline, candidate string, target rolloutPowerTarget) {
	t.Helper()
	primary, _, _ := newPITRClusters(t)
	db := primary.start(t)
	rolloutMigrate(t, baseline, primary.dsn())
	seedTakeoverRollout(t, db, target)
	old := startRolloutAPI(t, baseline, primary.dsn(), rolloutAddress(t))
	old.credential = rolloutAuditToken
	old.waitProbe(t, "/readyz", http.StatusOK)
	query := "?" + (url.Values{"account": {target.provider}, "region": {target.region}}).Encode()
	policies := []takeoverRolloutPolicy{
		{asset: target.instance, path: rolloutProject + "/assets/instances/" + target.instance + "/power-management" + query,
			table: "cmp_instance_power_management", restricted: inventory.PowerManagementInput{Mode: "external", Coverage: "lifecycle"},
			expanded: inventory.PowerManagementInput{Mode: "external", Coverage: "power"}},
		{asset: target.parked, path: rolloutProject + "/assets/volumes/" + target.parked + "/management" + query,
			table: "cmp_asset_management_modes", restricted: inventory.PowerManagementInput{Mode: "external"},
			expanded: inventory.PowerManagementInput{Mode: "platform"}},
	}
	for i := range policies {
		policy := &policies[i]
		initial := decodeRollout[inventory.PowerManagement](t, old, http.MethodGet, policy.path, "", nil, http.StatusOK)
		if initial.Mode != "account" || initial.Revision != 0 || initial.OwnershipRevision < 1 {
			t.Fatalf("unexpected baseline management state: %+v", initial)
		}
		policy.restricted.OwnershipRevision = initial.OwnershipRevision
		policy.expanded.OwnershipRevision = initial.OwnershipRevision
		policy.set(t, old, 0, policy.restricted, http.StatusOK)
		policy.set(t, old, 1, policy.expanded, http.StatusOK)
		policy.check(t, old, 2, policy.expanded)
		policy.set(t, old, 2, policy.restricted, http.StatusOK)
	}

	next := startRolloutAPI(t, candidate, primary.dsn(), rolloutAddress(t))
	next.credential = rolloutAuditToken
	next.waitProbe(t, "/readyz", http.StatusServiceUnavailable)
	reads := rolloutMigrateWithReads(t, old, candidate, primary.dsn(), policies[0].path)
	next.waitProbe(t, "/readyz", http.StatusOK)
	old.waitProbe(t, "/readyz", http.StatusOK)
	for _, policy := range policies {
		policy.set(t, old, 3, policy.expanded, http.StatusServiceUnavailable)
		policy.check(t, next, 3, policy.restricted)
		policy.set(t, next, 3, policy.expanded, http.StatusConflict)
		path := managementTakeoverPath(policy.path)
		pending := takeoverRolloutResponse[inventory.ManagementTakeover](t, next, http.MethodPost, path, 3, policy.expanded, http.StatusAccepted)
		review := next
		review.credential = managementReviewerToken
		decision := inventory.ManagementTakeoverReview{ID: pending.ID, Decision: "approve"}
		for range 2 {
			approved := takeoverRolloutResponse[inventory.ManagementTakeover](t, review, http.MethodPatch, path, -1, decision, http.StatusOK)
			if pending.Status != "pending" || approved.ID != pending.ID || approved.Status != "approved" {
				t.Fatalf("unexpected takeover decision: pending=%+v approved=%+v", pending, approved)
			}
		}
		verifyAppliedTakeover(t, db, pending.ID, policy.table, policy.asset, 4)
		policy.check(t, old, 4, policy.expanded)
		policy.set(t, old, 4, policy.restricted, http.StatusOK)
		policy.check(t, next, 5, policy.restricted)
	}

	next.stop()
	rolledBack := startRolloutAPI(t, baseline, primary.dsn(), next.address)
	rolledBack.credential = rolloutAuditToken
	rolledBack.waitProbe(t, "/readyz", http.StatusOK)
	for _, policy := range policies {
		policy.set(t, rolledBack, 5, policy.expanded, http.StatusServiceUnavailable)
		policy.check(t, rolledBack, 5, policy.restricted)
	}
	t.Logf("baseline migration read probes=%d; instance and volume restrictions survived application rollback", reads)
}

func seedTakeoverRollout(t *testing.T, db *sql.DB, target rolloutPowerTarget) {
	t.Helper()
	seedPowerDrillData(t, db, target.fixture(), target.parked)
	seedRolloutAuditReader(t, db)
	pitrExec(t, db, `INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant',$1,$2,'volume',1,now())`, target.provider, target.region)
	pitrExec(t, db, `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,$2,'fixture-volume','available',generation FROM cmp_inventory_scopes WHERE account_id=$1 AND kind='volume'`, target.provider, target.parked)
	seedRolloutManagementReviewer(t, db)
}

func seedRolloutManagementReviewer(t *testing.T, db *sql.DB) {
	t.Helper()
	pitrExec(t, db, `INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','takeover-reviewer','service','fixture','takeover-reviewer');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role)
		VALUES ('tenant','project','takeover-reviewer','approver');`)
	hash := sha256.Sum256([]byte(managementReviewerToken))
	pitrExec(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','takeover-reviewer',now()+interval '1 hour')`, hash[:])
}

func (p takeoverRolloutPolicy) set(t *testing.T, api rolloutAPI, revision int64, input inventory.PowerManagementInput, want int) {
	t.Helper()
	takeoverRolloutResponse[struct{}](t, api, http.MethodPut, p.path, revision, input, want)
}

func (p takeoverRolloutPolicy) check(t *testing.T, api rolloutAPI, revision int64, input inventory.PowerManagementInput) {
	t.Helper()
	got := decodeRollout[inventory.PowerManagement](t, api, http.MethodGet, p.path, "", nil, http.StatusOK)
	want := inventory.PowerManagement{Mode: input.Mode, Coverage: input.Coverage, Revision: revision, OwnershipRevision: input.OwnershipRevision}
	if got != want {
		t.Fatalf("%s policy = %+v, want %+v", p.path, got, want)
	}
}

func takeoverRolloutResponse[T any](t *testing.T, api rolloutAPI, method, path string, revision int64, input any, want int) T {
	t.Helper()
	payload, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	etag := ""
	if revision >= 0 {
		etag = strconv.Quote(strconv.FormatInt(revision, 10))
	}
	code, body, err := api.requestWithRevision(t.Context(), method, path, "", etag, payload)
	if err != nil || code != want {
		t.Fatalf("takeover rollout %s %s returned %d, want %d: %v %s", method, path, code, want, err, body)
	}
	var envelope struct{ Data T }
	if code < 300 {
		if err := json.Unmarshal(body, &envelope); err != nil {
			t.Fatal(err)
		}
	}
	return envelope.Data
}
