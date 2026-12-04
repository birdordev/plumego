package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/migrations"
)

func TestAcceptanceSiteInventoryFreshness(t *testing.T) {
	db, api := prepareFreshnessReport(t)
	execFreshness(t, db, `INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('lab','rack','compute','redfish','fixture-rack','private/rack','read_only'),
			('lab','edge','compute','kubernetes-site','fixture-edge','private/edge','read_only'),
			('foreign','rack','compute','redfish','foreign-rack','private/foreign','read_only');
		INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id)
		VALUES ('lab','rack','shared'),('lab','edge','shared');
		INSERT INTO cmp_inventory_schedules
			(tenant_id,account_id,region,kind,target_id,interval_seconds,enabled,next_at,scheduled_at,last_verified_success_at,last_verified_success_revision)
		VALUES ('lab','rack','dc','bare-metal','',60,true,now(),now()-interval '1 hour',NULL,NULL),
			('lab','edge','dev','kubernetes-cluster','',60,true,now(),now()-interval '1 hour',NULL,NULL),
			('lab','edge','dev','kubernetes-nodes','anchor-1',60,true,now(),now()-interval '1 hour',now()-interval '5 seconds',1),
			('lab','edge','dev','kubernetes-workloads','anchor-1',60,true,now(),now()-interval '1 hour',now()-interval '30 minutes',1),
			('lab','edge','dev','kubernetes-workload-watch','anchor-1',60,true,now(),now()-interval '1 hour',now()-interval '5 seconds',1),
			('lab','edge','dev','kubernetes-workloads','paused',60,false,now(),now()-interval '1 hour',now(),1),
			('foreign','rack','other','bare-metal','',60,true,now(),now()-interval '1 hour',NULL,NULL);
		INSERT INTO cmp_inventory_scopes
			(tenant_id,account_id,region,kind,credential_revision,lease_until,running,completed_at,completed_credential_revision)
		VALUES ('lab','rack','dc','bare-metal',1,now(),false,now()-interval '5 minutes',1),
			('lab','edge','dev','kubernetes-cluster',1,now(),false,now()-interval '5 minutes',1);
		INSERT INTO cmp_inventory_account_dispatch (tenant_id,account_id,last_claimed_at,cooldown_until)
		VALUES ('lab','edge',now(),now()+interval '5 minutes');`)

	path := freshnessPath + "?scope=site"
	result := getFreshnessReport(t, api, path)
	if result.Scope != "site" || result.Summary != (inventory.FreshnessSummary{Total: 5, Fresh: 4, Stale: 1}) ||
		len(result.Items) != 5 || result.ScopeFingerprint != "" || result.ScopeBindingFingerprint != "" {
		t.Fatalf("unexpected site summary: %+v", result)
	}
	for index, kind := range []string{"bare-metal", "kubernetes-cluster", "kubernetes-nodes", "kubernetes-workloads", "kubernetes-workload-watch"} {
		item := result.Items[index]
		if item.Kind != kind || (item.TargetID != "") != (index >= 2) ||
			item.CompletedAt == nil || (item.State == "stale") != (index == 3) ||
			(item.AccountCooldownUntil != nil) != (index >= 1 && index <= 3) {
			t.Fatalf("unexpected site plan: %+v", item)
		}
	}
	if result.Items[4].DispatchState != "ready" {
		t.Fatal("watch should ignore the ordinary inventory cooldown")
	}
	legacy := getFreshnessReport(t, api, freshnessPath+"?account=edge&scope_fingerprint=true")
	if legacy.Scope != "" || legacy.Summary.Total != 1 || legacy.Items[0].Kind != "kubernetes-cluster" || legacy.ScopeFingerprint == "" {
		t.Fatalf("legacy full-scan contract changed: %+v", legacy)
	}

	sharedPath := strings.Replace(path, "/compute/", "/shared/", 1)
	shared := getFreshnessReport(t, api, sharedPath)
	if shared.Summary.Total != 2 || len(shared.Items) != 2 || shared.Items[0].TargetID != "" || shared.Items[1].TargetID != "" {
		t.Fatalf("shared project exposed targeted plans: %+v", shared)
	}
	requireFreshnessStatus(t, freshnessRequest(t, api, strings.Replace(path, "/compute/", "/denied/", 1), freshnessToken), http.StatusForbidden)
	for _, query := range []string{"?scope=unknown", "?scope=site&scope=site", "?scope=site&scope_fingerprint=true"} {
		requireFreshnessStatus(t, freshnessRequest(t, api, freshnessPath+query, freshnessToken), http.StatusBadRequest)
	}
	first := getFreshnessReport(t, api, path+"&order=next_at&limit=4")
	if len(first.Items) != 4 || first.Summary != result.Summary || first.Next == "" {
		t.Fatalf("incorrect first site page: %+v", first)
	}
	next := getFreshnessReport(t, api, path+"&order=next_at&limit=4&after="+url.QueryEscape(first.Next))
	if len(next.Items) != 1 || next.Items[0].Kind != result.Items[4].Kind || next.Items[0].TargetID != "anchor-1" || next.Next != "" {
		t.Fatalf("incorrect second site page: %+v", next)
	}
	checkSiteFreshnessCLI(t, api)

	execFreshness(t, db, `UPDATE cmp_inventory_schedules SET scheduled_at=now()
		WHERE (tenant_id,account_id,kind)=('lab','edge','kubernetes-nodes')`)
	reactivated := getFreshnessReport(t, api, path+"&state=pending")
	if reactivated.Summary.Pending != 1 || len(reactivated.Items) != 1 || reactivated.Items[0].Kind != "kubernetes-nodes" ||
		reactivated.Items[0].CompletedAt != nil {
		t.Fatalf("old completion survived reactivation: %+v", reactivated)
	}
	execFreshness(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=2 WHERE (tenant_id,account_id)=('lab','edge');
		DELETE FROM cmp_cloud_account_grants WHERE (tenant_id,account_id,project_id)=('lab','edge','shared');`)
	rotated := getFreshnessReport(t, api, path+"&account=edge")
	if rotated.Summary.Total != 4 || rotated.Summary.Pending != 4 || getFreshnessReport(t, api, sharedPath).Summary.Total != 1 {
		t.Fatalf("credential rotation or grant change was ignored: %+v", rotated)
	}

	execFreshness(t, db, `INSERT INTO cmp_inventory_schedules
		(tenant_id,account_id,region,kind,target_id,interval_seconds,next_at,lease_until)
		SELECT 'lab','edge','dev','kubernetes-workload-watch','leased-'||n,60,now(),now()+n*interval '1 minute'
		FROM generate_series(1,$1::integer) AS n`, migrations.WorkloadWatchAccountLeaseLimit)
	busy := getFreshnessReport(t, api, path+"&account=edge&dispatch_state=account_busy")
	if len(busy.Items) != 1 || busy.Items[0].TargetID != "anchor-1" || busy.Items[0].AccountLeaseUntil == nil ||
		busy.DispatchSummary.Leased != migrations.WorkloadWatchAccountLeaseLimit {
		t.Fatalf("watch account lease limit not reflected: %+v", busy)
	}
}

func checkSiteFreshnessCLI(t *testing.T, api http.Handler) {
	t.Helper()
	server := httptest.NewTLSServer(api)
	defer server.Close()
	var output bytes.Buffer
	err := commands.RunGovernanceClient(t.Context(), []string{"inventory-freshness", "lab", "compute",
		"--scope", "site", "--provider", "redfish"}, server.URL, freshnessToken, nil, &output, server.Client().Transport)
	var report inventory.FreshnessReport
	if err != nil || json.Unmarshal(output.Bytes(), &report) != nil || report.Scope != "site" ||
		report.Summary.Total != 1 || len(report.Items) != 1 || report.Items[0].Account != "rack" || strings.Contains(output.String(), "private/") {
		t.Fatalf("unexpected site CLI report: %s, %v", &output, err)
	}
}
