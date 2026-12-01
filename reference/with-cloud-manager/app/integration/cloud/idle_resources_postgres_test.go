package cloudtest

import (
	"bytes"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	consolehttp "with-cloud-manager/app/handlers/console"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const idleResourcePath = "/v1/tenants/tenant/projects/source/governance/idle-resources"

func TestAcceptanceIdleResources(t *testing.T) {
	db, api, cookie := setupAccountInventory(t)
	store := inventory.NewStore(db)
	aliases := map[string]string{provider.TencentCVM: "tc", provider.AlibabaECS: "ali", provider.HuaweiECS: "hw"}
	scan := func(target rolloutPowerTarget) {
		t.Helper()
		account := aliases[target.provider]
		adapter := idleResourceAdapter(t, db, account, target)
		for _, kind := range []provider.Kind{provider.Volume, provider.ElasticIP} {
			claim, err := store.Claim(t.Context(), inventory.Key{Tenant: "tenant", Account: account, Region: target.region, Kind: kind}, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if _, done, err := store.ScanPage(t.Context(), claim, adapter); err != nil || !done {
				t.Fatalf("scan %s/%s: completed=%t error=%v", account, kind, done, err)
			}
		}
	}
	targets := priorityRolloutTargets()
	for _, target := range targets {
		scan(target)
	}
	list := func(path, token string, want int) inventory.IdleResources {
		t.Helper()
		var result inventory.IdleResources
		response := scheduleResponse(t, api, http.MethodGet, path, token, "", "", want)
		if want == http.StatusOK {
			testsupport.DecodeProjectData(t, response, &result)
		}
		return result
	}
	all := list(idleResourcePath, inventoryViewerToken, http.StatusOK)
	if len(all.Items) != 6 || all.Next != "" {
		t.Fatalf("unexpected candidate count: %+v", all)
	}
	wantIDs := map[string]string{
		"tc/volume": "disk-idle", "ali/volume": "d-idle", "hw/volume": "10000000-0000-4000-8000-000000000001",
		"tc/elastic-ip": "eip-idle", "ali/elastic-ip": "eip-idle", "hw/elastic-ip": "20000000-0000-4000-8000-000000000001",
	}
	for _, row := range all.Items {
		key := row.Account + "/" + string(row.Kind)
		if row.ID != wantIDs[key] || row.ObservedAt.IsZero() || row.CompletedAt.Before(row.ObservedAt) || (row.Kind == provider.Volume) != (row.SizeGiB != nil) {
			t.Fatalf("invalid idle candidate: %+v", row)
		}
		delete(wantIDs, key)
	}
	if len(wantIDs) != 0 {
		t.Fatalf("candidate kinds missing: %v", wantIDs)
	}
	first := list(idleResourcePath+"?limit=2", inventoryViewerToken, http.StatusOK)
	second := list(idleResourcePath+"?limit=4&cursor="+url.QueryEscape(first.Next), inventoryViewerToken, http.StatusOK)
	if len(first.Items) != 2 || len(second.Items) != 4 || second.Items[0].Account != all.Items[2].Account || second.Items[0].Kind != all.Items[2].Kind || second.Next != "" {
		t.Fatalf("unexpected continuation: %+v %+v", first, second)
	}
	list(idleResourcePath+"?kind=volume&cursor="+url.QueryEscape(first.Next), inventoryViewerToken, http.StatusBadRequest)
	list(idleResourcePath+"?kind=snapshot", inventoryViewerToken, http.StatusBadRequest)
	list(strings.Replace(idleResourcePath, "/tenants/tenant/", "/tenants/foreign/", 1), inventoryViewerToken, http.StatusForbidden)
	dest := strings.Replace(idleResourcePath, "/projects/source/", "/projects/dest/", 1)
	if rows := list(dest, inventoryAdminToken, http.StatusOK); len(rows.Items) != 2 || rows.Items[0].Account != "tc" || rows.Items[1].Account != "tc" {
		t.Fatalf("shared project saw the wrong inventory: %+v", rows)
	}
	accountInventoryCall(t, api, accountSourcePath+"/tc", inventoryAdminToken, `{"action":"unshare","target_project":"dest"}`, http.StatusOK)
	for _, target := range targets {
		if target.provider == provider.TencentCVM {
			scan(target)
		}
	}
	if rows := list(dest, inventoryAdminToken, http.StatusOK); len(rows.Items) != 0 {
		t.Fatalf("revoked grant still visible: %+v", rows)
	}
	verifyIdleResourceClients(t, api, cookie)
	verifyIdleResourceFences(t, db, store, api)
}

func verifyIdleResourceClients(t *testing.T, api http.Handler, cookie string) {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, idleResourcePath+"?kind=elastic-ip", nil)
	request.AddCookie(&http.Cookie{Name: consolehttp.ConsoleCookie, Value: cookie})
	response := httptest.NewRecorder()
	api.ServeHTTP(response, request)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "disk-idle") || !strings.Contains(response.Body.String(), "eip-idle") {
		t.Fatalf("browser session report: %d %s", response.Code, response.Body)
	}
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"idle-resources", "tenant", "source", "--account", "tc", "--kind", "volume"}
	if err := commands.RunGovernanceClient(t.Context(), args, server.URL, inventoryViewerToken, nil, &output, server.Client().Transport); err != nil ||
		!strings.Contains(output.String(), "disk-idle") || strings.Contains(output.String(), "eip-idle") {
		t.Fatalf("CLI report: %v %s", err, output.String())
	}
}

func verifyIdleResourceFences(t *testing.T, db *sql.DB, store inventory.Store, api http.Handler) {
	t.Helper()
	wantCount := func(filter string, count int) {
		t.Helper()
		var page inventory.IdleResources
		testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, idleResourcePath+"?"+filter, inventoryViewerToken, "", "", http.StatusOK), &page)
		if len(page.Items) != count {
			t.Fatalf("%s expected %d candidates: %+v", filter, count, page)
		}
	}
	const tencentVolume = "account=tc&kind=volume"
	execFreshness(t, db, `INSERT INTO cmp_instance_operations (operation_id,tenant_id,project_id,principal_id,scope_id,external_id,account_id,region,action,status,
		idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision,resource_kind)
		SELECT 'idle-busy','tenant','source','admin',scope_id,'disk-idle',account_id,region,'release-volume','awaiting_approval','idle-test',
		decode(repeat('00',32),'hex'),credential_revision,1,1,'volume' FROM cmp_inventory_scopes WHERE (tenant_id,account_id,kind)=('tenant','tc','volume')`)
	wantCount(tencentVolume, 0)
	execFreshness(t, db, `UPDATE cmp_instance_operations SET status='failed' WHERE operation_id='idle-busy'`)
	wantCount(tencentVolume, 1)
	claim, err := store.Claim(t.Context(), inventory.Key{Tenant: "tenant", Account: "tc", Region: "ap-guangzhou", Kind: provider.Volume}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	adapter := inventoryRepeatDiscovery(func(cursor string) (provider.Page, error) {
		if cursor == "" {
			return provider.Page{Objects: []provider.Object{{ID: "disk-idle", Status: "UNATTACHED", IdleCandidate: true}}, Next: "second"}, nil
		}
		return provider.Page{}, nil
	})
	claim, done, err := store.ScanPage(t.Context(), claim, adapter)
	if err != nil || done {
		t.Fatalf("partial scan: %t %v", done, err)
	}
	wantCount(tencentVolume, 0)
	if _, done, err := store.ScanPage(t.Context(), claim, adapter); err != nil || !done {
		t.Fatalf("complete scan: %t %v", done, err)
	}
	wantCount(tencentVolume, 1)
	execFreshness(t, db, `UPDATE cmp_inventory_objects SET observed_at=statement_timestamp()
		WHERE scope_id=(SELECT scope_id FROM cmp_inventory_scopes WHERE (tenant_id,account_id,kind)=('tenant','tc','volume')) AND external_id='disk-idle';
		UPDATE cmp_inventory_scopes SET completed_at=statement_timestamp()-interval '31 hours' WHERE (tenant_id,account_id,kind)=('tenant','ali','volume');
		UPDATE cmp_cloud_accounts SET credential_ref='fixture/ref/hw/rotated' WHERE (tenant_id,account_id)=('tenant','hw');`)
	wantCount(tencentVolume, 0)
	wantCount("account=ali", 1)
	wantCount("account=hw", 0)
}
