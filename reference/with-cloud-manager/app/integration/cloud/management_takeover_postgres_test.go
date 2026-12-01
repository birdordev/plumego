package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const managementReviewerToken = "fixture-management-takeover-reviewer-token"

func seedManagementReviewer(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, reviewer := range []struct{ id, token string }{
		{"takeover-reviewer", managementReviewerToken},
		{"takeover-peer", managementReviewerToken + "-peer"},
	} {
		execFreshness(t, db, `INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
			VALUES ('tenant',$1,'service','fixture',$1)`, reviewer.id)
		execFreshness(t, db, `INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role)
			VALUES ('tenant','source',$1,'approver')`, reviewer.id)
		hash := sha256.Sum256([]byte(reviewer.token))
		execFreshness(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
			VALUES ($1,'tenant',$2,now()+interval '10 minutes')`, hash[:], reviewer.id)
	}
}

func managementTakeoverPath(management string) string {
	management = strings.Replace(management, "/assets/instances/", "/assets/instance/", 1)
	management = strings.Replace(management, "/assets/volumes/", "/assets/volume/", 1)
	management = strings.Replace(management, "/assets/network-resources/", "/assets/", 1)
	return strings.Replace(strings.Replace(management, "/power-management?", "/management?", 1), "/management?", "/management/takeover?", 1)
}

func approveManagementChange(t *testing.T, api http.Handler, management, etag, input string) {
	t.Helper()
	scheduleResponse(t, api, "PUT", management, inventoryAdminToken, etag, input, 409)
	path := managementTakeoverPath(management)
	var pending inventory.ManagementTakeover
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, "POST", path, inventoryAdminToken, etag, input, 202), &pending)
	scheduleResponse(t, api, "PATCH", path, managementReviewerToken, "", fmt.Sprintf(`{"id":%q,"decision":"approve"}`, pending.ID), 200)
}

func TestAcceptanceManagementTakeover(t *testing.T) {
	db, api, _ := setupAccountInventory(t)
	seedManagementReviewer(t, db)
	verifyModeFixture(t, db, "tc")
	accountInventoryCall(t, api, accountSourcePath+"/tc", inventoryAdminToken, `{"action":"enable-write"}`, 200)
	execFreshness(t, db, `INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		SELECT tenant_id,account_id,'ap-guangzhou','cache-instance',credential_revision,now() FROM cmp_cloud_accounts WHERE (tenant_id,account_id)=('tenant','tc');
		INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,'cache-takeover','cache','available',generation FROM cmp_inventory_scopes WHERE kind='cache-instance'`)
	const mode = "/v1/tenants/tenant/projects/source/assets/cache-instance/cache-takeover/management?account=tc&region=ap-guangzhou"
	path := managementTakeoverPath(mode)
	readMode := func() inventory.ManagementMode {
		t.Helper()
		var result inventory.ManagementMode
		testsupport.DecodeProjectData(t, scheduleResponse(t, api, "GET", mode, inventoryViewerToken, "", "", 200), &result)
		return result
	}
	input := func(value string, ownership int64) string {
		return fmt.Sprintf(`{"mode":%q,"ownership_revision":"%d"}`, value, ownership)
	}
	ownership := readMode().OwnershipRevision
	external, observe, platform := input("external", ownership), input("observe", ownership), input("platform", ownership)
	scheduleResponse(t, api, "PUT", mode, inventoryAdminToken, `"0"`, external, 200)
	scheduleResponse(t, api, "POST", path, inventoryViewerToken, `"1"`, platform, 403)
	scheduleResponse(t, api, "POST", path, inventoryAdminToken, `"0"`, platform, 412)
	scheduleResponse(t, api, "POST", path, inventoryAdminToken, `"1"`, observe, 409)
	denied := scheduleResponse(t, api, "PUT", mode, inventoryAdminToken, `"1"`, platform, 409)
	if !strings.Contains(denied.Body.String(), `"management_takeover_required"`) {
		t.Fatalf("takeover requirement was not identified: %s", denied.Body)
	}
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	if err := commands.RunManagementTakeoverClient(t.Context(), []string{"takeover-request", "tenant", "source", "tc", "ap-guangzhou", "cache-instance", "cache-takeover", "1"},
		server.URL, inventoryAdminToken, strings.NewReader(platform), &output, server.Client().Transport); err != nil || !strings.Contains(output.String(), `"status":"pending"`) {
		t.Fatalf("CLI could not request takeover: %v %s", err, output.String())
	}
	submit := func(etag string) inventory.ManagementTakeover {
		t.Helper()
		var pending inventory.ManagementTakeover
		testsupport.DecodeProjectData(t, scheduleResponse(t, api, "POST", path, inventoryAdminToken, etag, platform, 202), &pending)
		return pending
	}
	read := func() *inventory.ManagementTakeover {
		t.Helper()
		var result struct{ Pending *inventory.ManagementTakeover }
		testsupport.DecodeProjectData(t, scheduleResponse(t, api, "GET", path, managementReviewerToken, "", "", 200), &result)
		return result.Pending
	}
	decision := func(id, value string) string { return fmt.Sprintf(`{"id":%q,"decision":%q}`, id, value) }
	first := submit(`"1"`)
	if pending := read(); pending == nil || pending.ID != first.ID {
		t.Fatalf("approval did not see the replayed request: %+v", pending)
	}
	if active := readMode(); active.Mode != "external" || active.Revision != 1 {
		t.Fatalf("unreviewed takeover changed write authority: %+v", active)
	}
	scheduleResponse(t, api, "PATCH", path, inventoryAdminToken, "", decision(first.ID, "approve"), 403)
	scheduleResponse(t, api, "GET", strings.Replace(path, "/source/", "/dest/", 1), inventoryAdminToken, "", "", 403)
	scheduleResponse(t, api, "PUT", mode, inventoryAdminToken, `"1"`, observe, 200)
	scheduleResponse(t, api, "PATCH", path, managementReviewerToken, "", decision(first.ID, "approve"), 412)
	if read() != nil {
		t.Fatal("a stale request remained pending")
	}
	second := submit(`"2"`)
	scheduleResponse(t, api, "PATCH", path, managementReviewerToken, "", decision(second.ID, "reject"), 200)
	scheduleResponse(t, api, "PATCH", path, managementReviewerToken, "", decision(second.ID, "approve"), 409)
	third := submit(`"2"`)
	execFreshness(t, db, `UPDATE cmp_asset_management_takeovers SET created_at=now()-interval '2 days',expires_at=now()-interval '1 day' WHERE request_id=$1`, third.ID)
	scheduleResponse(t, api, "PATCH", path, managementReviewerToken, "", decision(third.ID, "approve"), 409)
	fourth := submit(`"2"`)
	execFreshness(t, db, `UPDATE cmp_memberships SET revision=revision+1 WHERE (tenant_id,project_id,principal_id)=('tenant','source','admin')`)
	scheduleResponse(t, api, "PATCH", path, managementReviewerToken, "", decision(fourth.ID, "approve"), 412)
	fifth := submit(`"2"`)
	execFreshness(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1 WHERE (tenant_id,account_id)=('tenant','tc')`)
	scheduleResponse(t, api, "PATCH", path, managementReviewerToken, "", decision(fifth.ID, "approve"), 412)
	platform = input("platform", readMode().OwnershipRevision)
	last := submit(`"2"`)
	verifyConcurrentManagementReview(t, db, last.ID)
	var applied inventory.ManagementMode
	r := scheduleResponse(t, api, "GET", mode, inventoryViewerToken, "", "", 200)
	testsupport.DecodeProjectData(t, r, &applied)
	if r.Header().Get("ETag") != `"3"` || applied.Mode != "platform" || read() != nil {
		t.Fatalf("approval was not applied once: %+v", applied)
	}
	var reviewed int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit WHERE action='review-management-takeover' AND subject_id=$1`, last.ID).Scan(&reviewed); err != nil || reviewed != 1 {
		t.Fatalf("unexpected review audit count: %d %v", reviewed, err)
	}
}

func verifyConcurrentManagementReview(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	target := inventory.AssetManagementTarget{Account: "tc", Region: "ap-guangzhou", ID: "cache-takeover", Kind: provider.CacheInstance}
	scope := identity.Scope{Tenant: "tenant", Project: "source"}
	store := inventory.NewStore(db)
	input := inventory.ManagementTakeoverReview{ID: id, Decision: "approve"}
	type outcome struct {
		token string
		err   error
	}
	results := make(chan outcome, 2)
	for _, token := range []string{managementReviewerToken, managementReviewerToken + "-peer"} {
		go func() {
			_, err := store.ReviewManagementTakeover(t.Context(), token, scope, target, input)
			results <- outcome{token, err}
		}()
	}
	var winner string
	for range 2 {
		result := <-results
		if result.err == nil && winner == "" {
			winner = result.token
		} else if !errors.Is(result.err, identity.ErrAccountConflict) {
			t.Fatalf("unexpected concurrent review outcome: %v", result.err)
		}
	}
	if winner == "" {
		t.Fatal("no approval applied")
	}
	if replay, err := store.ReviewManagementTakeover(t.Context(), winner, scope, target, input); err != nil || replay.Status != "approved" {
		t.Fatalf("review replay failed: %+v %v", replay, err)
	}
}
