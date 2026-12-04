package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

func TestAcceptanceRedfishInventory(t *testing.T) {
	db := dbtest.Open(t)
	seedInventoryProviderProject(t, db)
	ctx := t.Context()
	const ref = "fixture/redfish"
	const projects = "/v1/tenants/tenant/projects/"
	const uuid = "6dfa9bd0-98bf-49a1-ad93-a98567937e16"
	const firstID = "10101010-2121-4343-8282-545454545454"
	const secondID = "20202020-3131-4444-8383-656565656565"
	const systems = "/redfish/v1/Systems"
	const managers = "/redfish/v1/Managers"
	var fault atomic.Int32
	var firstOff atomic.Bool
	var hardwareRevision atomic.Int32
	var reads atomic.Int32
	var authenticatedReads atomic.Int32
	var lastAuthorizedRead atomic.Int32
	server := httptest.NewTLSServer(withRedfishSessionFixture(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		user, pass, ok := r.BasicAuth()
		if ok {
			authenticatedReads.Add(1)
		}
		root := r.URL.Path == "/redfish/v1/"
		if r.Method != http.MethodGet || (root && r.Header.Get("Authorization") != "") ||
			(!root && (!ok || user != "reader" || pass != "fixture-secret")) {
			t.Error("unexpected Redfish method or credential")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		write := func(body string) {
			w.Header().Set("Content-Type", "application/json")
			if _, err := w.Write([]byte(body)); err != nil {
				t.Error(err)
			}
		}
		if (root && fault.CompareAndSwap(7, 0)) || (r.URL.Path == managers+"/bmc" && fault.CompareAndSwap(6, 0)) {
			if _, err := db.ExecContext(r.Context(), `UPDATE cmp_memberships SET revision=revision+1
				WHERE (tenant_id,project_id)=('tenant','project')`); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}
		switch r.URL.RequestURI() {
		case "/redfish/v1/":
			id := strings.ToUpper(uuid)
			if fault.Load() == 1 {
				id = firstID
			}
			write(`{"UUID":"` + id + `","Systems":{"@odata.id":"` + systems + `/"},"RedfishVersion":"1.16.0","Managers":{"@odata.id":"` + managers + `"},` +
				`"Links":{"Sessions":{"@odata.id":"` + fixtureSessionCollection + `"}}}`)
		case systems + "/":
			if fault.CompareAndSwap(8, 0) {
				if _, err := db.ExecContext(r.Context(), `UPDATE cmp_cloud_accounts
					SET credential_revision=credential_revision+1 WHERE (tenant_id,account_id)=('tenant','bmc')`); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				lastAuthorizedRead.Store(reads.Load())
			}
			if fault.CompareAndSwap(9, 0) {
				if _, err := db.ExecContext(r.Context(), `UPDATE cmp_inventory_scopes SET lease_until=clock_timestamp()
					WHERE (tenant_id,account_id,region,kind)=('tenant','bmc','site-a','bare-metal')`); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				lastAuthorizedRead.Store(reads.Load())
			}
			next := "//" + r.Host + systems + "?page=2"
			if fault.Load() == 4 {
				next = "https://192.0.2.10/redfish/v1/Systems?page=2"
			}
			write(`{"Members@odata.count":4,"Members":[{"@odata.id":"` + systems + `/one"},{"@odata.id":"` + systems + `/empty-slot"}],"Members@odata.nextLink":"` + next + `"}`)
		case systems + "?page=2":
			if fault.Load() == 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if fault.Load() == 3 {
				write(`{"Members@odata.count":4,"Members":[{"@odata.id":"` + systems + `/two"}]}`)
				return
			}
			write(`{"Members@odata.count":4,"Members":[{"@odata.id":"` + systems + `/two"},{"@odata.id":"` + systems + `/virtual"}]}`)
		case systems + "/empty-slot":
			write(`{"@odata.id":"` + systems + `/empty-slot","SystemType":null,"Name":null,"UUID":null,"Status":{"State":"Absent"}}`)
		case systems + "/one", systems + "/two", systems + "/virtual":
			id, kind, power := firstID, "Physical", "On"
			if firstOff.Load() {
				power = "Off"
			}
			if r.URL.Path == systems+"/two" {
				id, power = secondID, "Off"
				if fault.Load() == 5 {
					id = firstID
				}
			}
			if r.URL.Path == systems+"/virtual" {
				kind = "Virtual"
			}
			hardware := ""
			if r.URL.Path == systems+"/one" {
				hardware = redfishInventoryHardware(hardwareRevision.Load())
			}
			write(`{"@odata.id":"` + r.URL.Path + `","UUID":"` + id + `","Name":"Node","SystemType":"` + kind + `","PowerState":"` + power +
				`","BiosVersion":"3.2.1","Links":{"ManagedBy":[{"@odata.id":"` + managers + `/bmc"}]}` + hardware + `}`)
		case managers + "/bmc":
			write(`{"@odata.id":"` + managers + `/bmc","@odata.type":"#Manager.v1_14_0.Manager","ManagerType":"BMC","FirmwareVersion":"7.1.12.0",
				"Links":{"ManagerForServers":[{"@odata.id":"` + systems + `/one"},{"@odata.id":"` + systems + `/two"}]}}`)
		default:
			t.Errorf("unexpected Redfish request: %s", r.URL.RequestURI())
			w.WriteHeader(http.StatusNotFound)
		}
	}, "fixture-secret", false))
	defer server.Close()

	profile := cloud.RedfishProfile{Ref: ref, CredentialRevision: 2, Config: redfish.Config{Endpoint: server.URL, Site: "site-a", UUID: uuid,
		User: "reader", Password: "fixture-secret",
		CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))}}
	path := filepath.Join(t.TempDir(), "redfish.json")
	saveProfile := func() {
		t.Helper()
		data, err := json.Marshal(profile)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	saveProfile()
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, endpoint, data string, status int, match ...string) string {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, method, projects+endpoint, strings.NewReader(data))
		r.Header.Set("Authorization", "Bearer "+vSphereFixtureBearer)
		if data != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if len(match) != 0 {
			r.Header.Set("If-Match", match[0])
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != status || strings.Contains(w.Body.String(), profile.Password) {
			t.Fatalf("unexpected Redfish account response: %d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	request("POST", "project/cloud-accounts", `{"id":"bmc","provider":"redfish","credential_ref":"`+ref+`"}`, 201)
	request("POST", "project/cloud-accounts", `{"id":"unbound","provider":"redfish","credential_ref":"fixture/unbound"}`, 201)
	const transferBody = `{"action":"transfer","target_project":"other"}`
	request("PATCH", "project/cloud-accounts/unbound", transferBody, 200, `"1"`)
	request("GET", "other/cloud-accounts/unbound", "", 200)
	accountTransfer := func(revision int64, status int) {
		t.Helper()
		request("PATCH", "project/cloud-accounts/bmc", transferBody, status, strconv.Quote(strconv.FormatInt(revision, 10)))
	}
	verify := []string{"verify-redfish", "tenant", "bmc"}
	scan := []string{"scan-redfish", "tenant", "bmc", "site-a", "bare-metal"}
	if !cloudmanager.ValidCommand(verify) || !cloudmanager.ValidCommand(scan) {
		t.Fatal("Redfish CLI commands unavailable")
	}
	if err := cloud.RunRedfish(ctx, db, scan, path, nil); err == nil || reads.Load() != 0 {
		t.Fatalf("pending account reached the BMC: %v", err)
	}
	profile.EndpointNetworks = []string{"192.0.2.0/24"}
	saveProfile()
	if err := cloud.RunRedfish(ctx, db, verify, path, nil); !provider.IsFailure(err, provider.Unauthorized) || reads.Load() != 0 {
		t.Fatalf("Redfish verification dialed an endpoint outside the configured networks: %v", err)
	}
	profile.EndpointNetworks = []string{"127.0.0.1/32", "::1/128"}
	saveProfile()
	for _, failure := range []int32{1, 2, 3, 4, 5} {
		fault.Store(failure)
		if err := cloud.RunRedfish(ctx, db, verify, path, nil); err == nil {
			t.Fatalf("invalid BMC response verified account: %d", failure)
		}
		if failure == 1 && authenticatedReads.Load() != 0 {
			t.Fatal("credentials crossed an unverified BMC identity")
		}
	}
	fault.Store(0)
	if err := cloud.RunRedfish(ctx, db, verify, path, nil); err != nil {
		t.Fatal(err)
	}
	binding, err := identity.NewStore(db).CloudAccountBinding(ctx, "tenant", "bmc")
	if err != nil || binding.Mode != "read_only" || binding.RemoteIdentity != "redfish:"+uuid+":site-a" {
		t.Fatalf("wrong Redfish binding: %+v %v", binding, err)
	}
	accountTransfer(binding.Revision, 409)
	profile.Site = "wrong-site"
	saveProfile()
	before := authenticatedReads.Load()
	if err := cloud.RunRedfish(ctx, db, verify, path, nil); !provider.IsFailure(err, provider.Unauthorized) || authenticatedReads.Load() != before {
		t.Fatalf("site mismatch authenticated against the BMC: %v", err)
	}
	profile.Site = "site-a"
	saveProfile()
	pitrExec(t, db, `INSERT INTO cmp_cloud_read_budgets(provider,remote_identity,region,api_class,min_interval_ms,next_at)
		VALUES ('redfish',$1,'site-a','identity',10,clock_timestamp()+interval '1 hour')`, binding.RemoteIdentity)
	startReads := reads.Load()
	if err := cloud.RunRedfish(ctx, db, scan, path, nil); !provider.IsFailure(err, provider.Throttled) || reads.Load() != startReads {
		t.Errorf("manual scan bypassed the shared identity budget: requests=%d error=%v", reads.Load()-startReads, err)
	}
	pitrExec(t, db, `DELETE FROM cmp_cloud_read_budgets WHERE provider='redfish' AND remote_identity=$1`, binding.RemoteIdentity)
	profile.AuthMode = "session"
	saveProfile()
	pitrExec(t, db, `INSERT INTO cmp_cloud_read_budgets(provider,remote_identity,region,api_class,min_interval_ms)
		VALUES ('redfish',$1,'site-a','identity',20)`, binding.RemoteIdentity)
	if err := cloud.RunRedfish(ctx, db, []string{"scan-redfish", "tenant", "bmc", "-", "region"}, path, nil); err != nil {
		t.Fatal(err)
	}
	pitrExec(t, db, `DELETE FROM cmp_cloud_read_budgets WHERE provider='redfish' AND remote_identity=$1`, binding.RemoteIdentity)
	if err := cloud.RunRedfish(ctx, db, scan, path, nil); err != nil {
		t.Fatal(err)
	}
	assertRedfishHardwareEvidence(t, db, path, firstID, uuid, &fault, &reads)
	const assets = "/assets?kind=bare-metal"
	body := request("GET", "project"+assets, "", 200)
	if !strings.Contains(body, firstID) || !strings.Contains(body, secondID) || strings.Count(body, `"name":"Node"`) != 2 ||
		strings.Contains(body, "empty-slot") {
		t.Fatalf("wrong bare-metal inventory: %s", body)
	}
	if body := request("GET", "other"+assets, "", 200); strings.Contains(body, firstID) || strings.Contains(body, secondID) {
		t.Fatal("bare-metal inventory crossed projects")
	}
	checkRedfishInventoryHardware(t, request, firstID, secondID, &hardwareRevision, func() error {
		return cloud.RunRedfish(ctx, db, scan, path, nil)
	})
	transfer := func(system string, revision int64, status int) {
		t.Helper()
		request("PATCH", "project/assets/ownership", `{"account":"bmc","region":"site-a","kind":"bare-metal","asset_id":"`+
			system+`","target_project":"other"}`, status, strconv.Quote(strconv.FormatInt(revision, 10)))
	}
	transfer(firstID, binding.Revision, 409)
	if _, err := db.ExecContext(ctx, `UPDATE cmp_inventory_objects SET observed_at=statement_timestamp()-interval '11 minutes'
		WHERE external_id=$1`, secondID); err != nil {
		t.Fatal(err)
	}
	transfer(secondID, binding.Revision, 409)
	for _, failure := range []int32{2, 4} {
		fault.Store(failure)
		if err := cloud.RunRedfish(ctx, db, scan, path, nil); err == nil {
			t.Fatalf("incomplete inventory succeeded with fault %d", failure)
		}
		if body := request("GET", "project"+assets, "", 200); !strings.Contains(body, secondID) || strings.Contains(body, "missing_candidate") {
			t.Fatalf("incomplete scan changed published inventory: %s", body)
		}
	}
	transfer(secondID, binding.Revision, 409)
	fault.Store(0)
	const schedulePath = projects + "project/cloud-accounts/bmc/inventory-schedules"
	const scheduleBody = `{"region":"site-a","kind":"bare-metal","interval_seconds":300,"enabled":true}`
	scheduleResponse(t, app, "POST", schedulePath, vSphereFixtureBearer, "", strings.Replace(scheduleBody, "site-a", "other-site", 1), 400)
	scheduleResponse(t, app, "POST", schedulePath, vSphereFixtureBearer, "", strings.Replace(scheduleBody, "bare-metal", "instance", 1), 400)
	scheduleResponse(t, app, "POST", strings.Replace(schedulePath, "/projects/project/", "/projects/other/", 1), vSphereFixtureBearer, "", scheduleBody, 403)
	schedule := decodeSchedule(t, scheduleResponse(t, app, "POST", schedulePath, vSphereFixtureBearer, "", scheduleBody, 201))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil))
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	stop()
	wait()
	request("PATCH", "project/cloud-accounts/bmc", `{"action":"rotate","credential_ref":"`+ref+`"}`, http.StatusOK,
		strconv.Quote(strconv.FormatInt(binding.Revision, 10)))
	staleProfile := profile
	beforeVerify := reads.Load()
	if err := cloud.RunRedfish(ctx, db, verify, path, nil); !provider.IsFailure(err, provider.Unauthorized) || reads.Load() != beforeVerify {
		t.Fatalf("stale profile reached the BMC during account verification: %v", err)
	}
	pending, err := identity.NewStore(db).CloudAccountBinding(ctx, "tenant", "bmc")
	if err != nil || pending.Mode != "pending" || pending.Revision != binding.Revision+1 {
		t.Fatalf("unexpected binding after rotation: %+v (%v)", pending, err)
	}
	nextRevision := pending.Revision + 1
	profile.CredentialRevision = nextRevision
	saveProfile()
	if err := cloud.RunRedfish(ctx, db, verify, path, nil); err != nil {
		t.Fatal(err)
	}
	transfer(secondID, nextRevision, 409)
	if err := cloud.RunRedfish(ctx, db, scan, path, nil); err != nil {
		t.Fatal(err)
	}
	currentProfile := profile
	profile = staleProfile
	saveProfile()
	assertStaleRedfishReadProfiles(t, db, scan, path, firstID, schedule.ID, ref, &reads)
	profile = currentProfile
	saveProfile()
	pitrExec(t, db, `UPDATE cmp_inventory_schedules SET next_at=clock_timestamp() WHERE schedule_id=$1::bigint`, schedule.ID)
	stop, wait = runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil))
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	stop()
	wait()
	transfer(secondID, nextRevision, 409)
	pitrExec(t, db, `INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('tenant','bmc','other')`)
	transfer(secondID, nextRevision, 200)
	if body := request("GET", "other"+assets+"&ownership=manual", "", 200); !strings.Contains(body, secondID) || strings.Contains(body, firstID) {
		t.Fatalf("unexpected ownership after transfer: %s", body)
	}
	if body := request("GET", "project"+assets, "", 200); !strings.Contains(body, firstID) || strings.Contains(body, secondID) {
		t.Fatalf("source project did not retain only the untransferred device: %s", body)
	}
	accountTransfer(nextRevision, 409)
	firstOff.Store(true)
	if err := cloud.RunRedfish(ctx, db, scan, path, nil); err != nil {
		t.Fatal(err)
	}
	transfer(firstID, nextRevision, 200)
	checkAccountTransferReclaim(t, db, secondID, nextRevision+1, func() { accountTransfer(nextRevision, 409) })
	checkAccountTransferSubscription(t, db, func() { accountTransfer(nextRevision, 409) })
	accountTransfer(nextRevision, 200)
	request("GET", "project/cloud-accounts/bmc", "", 403)
	request("GET", "other/cloud-accounts/bmc", "", 200)
	if _, err := db.ExecContext(ctx, `UPDATE cmp_cloud_accounts SET mode='write_enabled' WHERE account_id='bmc'`); err != nil {
		t.Fatal(err)
	}
	scope := identity.Scope{Tenant: "tenant", Project: "other", Principal: "admin"}
	if _, err := identity.NewStore(db).AuthorizeAccount(ctx, scope, "bmc", identity.Execute); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("Redfish write authorization did not fail closed: %v", err)
	}
	active, err := identity.NewStore(db).CloudAccountBinding(ctx, "tenant", "bmc")
	if err != nil {
		t.Fatal(err)
	}
	profile.CredentialRevision = active.Revision
	saveProfile()
	assertStopped := func(injected int32) {
		t.Helper()
		fault.Store(injected)
		lastAuthorizedRead.Store(0)
		if err := cloud.RunRedfish(ctx, db, scan, path, nil); !errors.Is(err, inventory.ErrStale) ||
			lastAuthorizedRead.Load() == 0 || reads.Load() != lastAuthorizedRead.Load() {
			t.Fatalf("manual scan did not stop at fault %d: last authorized=%d total=%d error=%v", injected, lastAuthorizedRead.Load(), reads.Load(), err)
		}
	}
	assertStopped(9)
	assertStopped(8)
	profile.CredentialRevision++
	saveProfile()
	if err := cloud.RunRedfish(ctx, db, scan, path, nil); err != nil {
		t.Fatalf("fresh credentials could not resume the manual scan: %v", err)
	}
}

func assertStaleRedfishReadProfiles(t *testing.T, db *sql.DB, scan []string, path, system, scheduleID, ref string, reads *atomic.Int32) {
	t.Helper()
	before := reads.Load()
	if err := cloud.RunRedfish(t.Context(), db, scan, path, nil); !provider.IsFailure(err, provider.Unauthorized) || reads.Load() != before {
		t.Fatalf("stale manual scan reached the BMC: %v", err)
	}
	var output bytes.Buffer
	args := []string{"tenant", "project", "bmc", "site-a", system}
	if err := cloud.RunRedfishHardwareEvidence(t.Context(), inventory.NewStore(db), args, vSphereFixtureBearer, path, &output); err == nil || output.Len() != 0 || reads.Load() != before {
		t.Fatalf("stale hardware evidence profile reached the BMC: %v", err)
	}
	pitrExec(t, db, `UPDATE cmp_inventory_schedules SET next_at=clock_timestamp() WHERE schedule_id=$1::bigint`, scheduleID)
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil))
	defer func() { stop(); wait() }()
	waitSiteScheduleOutcome(t, db, scheduleID, "failure")
	if reads.Load() != before {
		t.Fatal("stale scheduled profile reached the BMC")
	}
}

func assertRedfishHardwareEvidence(t *testing.T, db *sql.DB, path, system, service string, fault, reads *atomic.Int32) {
	t.Helper()
	args := []string{"tenant", "project", "bmc", "site-a", system}
	if !cloudmanager.ValidCommand(append([]string{"verify-redfish-hardware"}, args...)) {
		t.Fatal("Redfish hardware evidence CLI command unavailable")
	}
	var output bytes.Buffer
	collect := func(project string) error {
		output.Reset()
		args[1] = project
		return cloud.RunRedfishHardwareEvidence(t.Context(), inventory.NewStore(db), args, vSphereFixtureBearer, path, &output)
	}
	before := reads.Load()
	if err := collect("other"); err == nil || output.Len() != 0 || reads.Load() != before {
		t.Fatal("another project reached the BMC")
	}
	if err := collect("project"); err != nil {
		t.Fatal(err)
	}
	var report cloud.RedfishHardwareEvidence
	if err := json.Unmarshal(output.Bytes(), &report); err != nil || report.Version != 1 || report.Provider != "redfish" ||
		report.Project != "project" || report.Account != "bmc" || report.Site != "site-a" || report.CredentialRevision < 1 ||
		report.OwnershipRevision < 1 || report.CheckedAt.Before(report.StartedAt) ||
		report.Observation.SystemUUID != system || report.Observation.ServiceUUID != service ||
		report.Observation.RedfishVersion != "1.16.0" || report.Observation.PowerState != "on" ||
		len(report.Observation.BMCFirmware) != 1 || report.Observation.BMCFirmware[0] != "7.1.12.0" {
		t.Fatalf("unexpected Redfish hardware evidence: %+v %v", report, err)
	}
	for _, private := range []string{"fixture-secret", vSphereFixtureBearer, "/redfish/", "https://"} {
		if bytes.Contains(output.Bytes(), []byte(private)) {
			t.Fatal("hardware evidence disclosed credentials or a management endpoint")
		}
	}
	fault.Store(6)
	if err := collect("project"); err == nil || output.Len() != 0 || fault.Load() != 0 {
		t.Fatalf("evidence survived changed membership: %v", err)
	}
	fault.Store(7)
	before = reads.Load()
	if err := collect("project"); err == nil || output.Len() != 0 || fault.Load() != 0 || reads.Load()-before != 1 {
		t.Fatalf("access revision change at the service root allowed additional BMC reads: requests=%d error=%v", reads.Load()-before, err)
	}

	remote := "redfish:" + service + ":site-a"
	pitrExec(t, db, `INSERT INTO cmp_cloud_read_budgets(provider,remote_identity,region,api_class,min_interval_ms,next_at)
		VALUES ('redfish',$1,'site-a','identity',25,clock_timestamp()+interval '1 hour'),
		       ('redfish',$1,'site-a','control-read',25,'-infinity')`, remote)
	before = reads.Load()
	if err := collect("project"); err == nil || output.Len() != 0 || reads.Load() != before {
		t.Fatalf("exhausted Redfish identity budget allowed evidence requests: requests=%d error=%v", reads.Load()-before, err)
	}
	pitrExec(t, db, `UPDATE cmp_cloud_read_budgets SET next_at=CASE WHEN api_class='identity' THEN '-infinity'::timestamptz
		ELSE clock_timestamp()+interval '1 hour' END WHERE provider='redfish' AND remote_identity=$1`, remote)
	if err := collect("project"); err == nil || output.Len() != 0 || reads.Load()-before != 2 {
		t.Fatalf("exhausted Redfish control budget allowed evidence requests: requests=%d error=%v", reads.Load()-before, err)
	}
	pitrExec(t, db, `UPDATE cmp_cloud_read_budgets SET next_at='-infinity'
		WHERE provider='redfish' AND remote_identity=$1`, remote)
	if err := collect("project"); err != nil {
		t.Fatalf("available shared budgets prevented evidence: %v", err)
	}
	var consumed int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_cloud_read_budgets
		WHERE provider='redfish' AND remote_identity=$1 AND next_at>'-infinity'`, remote).Scan(&consumed); err != nil || consumed != 2 {
		t.Fatalf("expected consumption of both Redfish budget classes: %d %v", consumed, err)
	}
	pitrExec(t, db, `DELETE FROM cmp_cloud_read_budgets WHERE provider='redfish' AND remote_identity=$1`, remote)
}

func checkAccountTransferReclaim(t *testing.T, db *sql.DB, system string, assetRevision int64, blocked func()) {
	t.Helper()
	ctx := t.Context()
	pitrExec(t, db, `INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','cleaner','service','fixture','cleaner'),('tenant','site-reviewer','service','fixture','site-reviewer');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role)
		VALUES ('tenant','other','cleaner','viewer'),('tenant','other','site-reviewer','approver')`)
	const reviewer = "fixture-redfish-account-transfer-reviewer"
	digest := sha256.Sum256([]byte(reviewer))
	pitrExec(t, db, `INSERT INTO cmp_service_tokens(tenant_id,principal_id,token_hash,expires_at)
		VALUES ('tenant','site-reviewer',$1,clock_timestamp()+interval '10 minutes')`, digest[:])
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "other"}
	reclaim, err := store.RequestBareMetalReclaim(ctx, vSphereFixtureBearer, scope, "account-transfer", assetRevision, operations.BareMetalReclaimInput{
		Account: "bmc", Site: "site-a", SystemID: system, Sanitizer: "cleaner",
	})
	if err != nil {
		t.Fatal(err)
	}
	blocked()
	var retained bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM cmp_cloud_account_grants
		WHERE (tenant_id,account_id,project_id)=('tenant','bmc','other'))`).Scan(&retained); err != nil || !retained {
		t.Fatalf("rejected account transfer cleared its project grant: %v", err)
	}
	if _, err := store.ReviewBareMetalReclaim(ctx, reviewer, scope, reclaim.ID, operations.BareMetalReclaimReview{Decision: "reject"}); err != nil {
		t.Fatal(err)
	}
}
