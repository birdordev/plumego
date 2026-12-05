package cloudtest

import (
	"bytes"
	"crypto/sha256"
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
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

func TestAcceptanceRedfishEventSubscription(t *testing.T) {
	checkRedfishEventSubscription(t, redfishSubscriptionSendScenario{})
}

func checkRedfishEventSubscription(t *testing.T, scenario redfishSubscriptionSendScenario) {
	t.Helper()
	db, app := prepareFreshnessReport(t)
	const account, ref, api = "subscription-bmc", "bmc/event-subscription", "https://manager.example.test"
	const remote = "redfish:" + powerBMC + ":lab"
	base := inventoryEventRoot(account)
	grant := base + "/inventory-event-sources/bmc-events"
	execFreshness(t, db, `UPDATE cmp_memberships SET role='admin' WHERE (tenant_id,project_id,principal_id)=('lab','compute','viewer');
		INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject) VALUES ('lab','bmc-events','service','fixture','bmc-events');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES ('lab','compute','bmc-events','viewer')`)
	sum := sha256.Sum256([]byte(inventoryEventBridgeToken))
	execFreshness(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'lab','bmc-events',now()+interval '1 hour')`, sum[:])
	execFreshness(t, db, `INSERT INTO cmp_cloud_accounts(tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('lab',$1,'compute','redfish',$2,$3,'read_only')`, account, remote, ref)
	schedule := scheduleResponse(t, app, http.MethodPost, base+"/inventory-schedules", freshnessToken, "",
		`{"region":"lab","kind":"bare-metal","interval_seconds":300,"enabled":true}`, 201)
	fixture := &redfishSubscriptionFixture{dropPost: true, dropDelete: true, password: "fixture-bmc-password"}
	var recoverDuringPreflight atomic.Bool
	bmc := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == eventCollectionPath && recoverDuringPreflight.Swap(false) {
			if err := setSubscriptionRecoveryFence(r.Context(), db, true); err != nil {
				t.Error(err)
			} else if err := setSubscriptionRecoveryFence(r.Context(), db, false); err != nil {
				t.Error(err)
			}
		}
		fixture.serve(t, w, r)
	}))
	defer bmc.Close()
	profile := cloud.RedfishProfile{Ref: ref, CredentialRevision: 1, Config: redfish.Config{Endpoint: bmc.URL, Site: "lab", UUID: powerBMC,
		User: "subscription-admin", Password: "fixture-bmc-password", AllowEventSubscriptions: true,
		CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: bmc.Certificate().Raw}))}}
	profilePath := filepath.Join(t.TempDir(), "event-subscription.json")
	saveSubscriptionFixtureProfile(t, profilePath, profile)
	run := func(action, baseURL, token string, extra ...string) (string, error) {
		t.Helper()
		args := append([]string{action, "lab", "compute", account, "lab"}, extra...)
		if !cloudmanager.ValidCommand(append([]string{"redfish-subscription"}, args...)) {
			t.Fatal("subscription command is unavailable")
		}
		var out bytes.Buffer
		err := cloud.RunRedfishSubscription(t.Context(), db, args, profilePath, baseURL, token, inventoryEventBridgeToken, &out, nil)
		if strings.Contains(out.String(), inventoryEventBridgeToken) || strings.Contains(out.String(), "fixture-bmc-password") {
			t.Fatal("BMC or event credentials were returned by the CLI")
		}
		return out.String(), err
	}
	assertStatus := func(action, expected string) {
		t.Helper()
		out, err := run(action, api, freshnessToken)
		var result struct{ Status string }
		if err != nil || json.Unmarshal([]byte(out), &result) != nil || result.Status != expected {
			t.Fatalf("%s got %q, want status %s: %v", action, out, expected, err)
		}
	}
	assertCalls := func(posts, deletes int) {
		t.Helper()
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		if fixture.posts != posts || fixture.deletes != deletes {
			t.Fatalf("unexpected remote mutations: POST=%d DELETE=%d", fixture.posts, fixture.deletes)
		}
	}
	assertStatus("status", "absent")
	if _, err := run("enable", api, inventoryEventBridgeToken); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("a viewer managed the BMC subscription: %v", err)
	}
	if _, err := run("enable", api, freshnessToken); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("creation accepted a service identity without an event grant: %v", err)
	}
	assertCalls(0, 0)
	scheduleResponse(t, app, http.MethodPut, grant, freshnessToken, `"0"`, `{"active":true}`, 200)
	if _, err := run("enable", api, freshnessToken); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("a read-only cloud account registered a BMC subscription: %v", err)
	}
	assertCalls(0, 0)
	scheduleResponse(t, app, http.MethodPatch, base, freshnessToken, `"1"`, `{"action":"enable-bare-metal-power"}`, 200)
	binding, err := identity.NewStore(db).CloudAccountBinding(t.Context(), "lab", account)
	if err != nil || binding.Mode != "write_enabled" || binding.Revision != 2 {
		t.Fatalf("account did not advance to a writable generation: %+v %v", binding, err)
	}
	profile.CredentialRevision = binding.Revision
	saveSubscriptionFixtureProfile(t, profilePath, profile)
	if scenario.operation != "" {
		fixture.mu.Lock()
		fixture.dropPost, fixture.dropDelete = false, false
		fixture.mu.Unlock()
		posts := 0
		if scenario.operation == "disable" {
			assertStatus("enable", "active")
			posts = 1
		}
		injectRedfishSubscriptionCommitChange(t, db, scenario.change)
		_, err := run(scenario.operation, api, freshnessToken)
		assertCalls(posts, 0)
		if !errors.Is(err, redfish.ErrSubscriptionNotSent) || !errors.Is(err, scenario.want) {
			t.Fatalf("派发复核返回 %v，期望 %v", err, scenario.want)
		}
		var stored string
		if err := db.QueryRowContext(t.Context(), `SELECT status FROM cmp_redfish_event_subscriptions
			WHERE (tenant_id,account_id)=('lab',$1)`, account).Scan(&stored); err != nil || stored != scenario.phase {
			t.Fatalf("订阅登记状态为 %q，期望 %q，错误 %v", stored, scenario.phase, err)
		}
		if scenario.phase == "deleting" {
			assertStatus("disable", "deleting")
			assertCalls(posts, 0)
		}
		return
	}
	setFrozen := func(frozen bool) {
		t.Helper()
		if err := setSubscriptionRecoveryFence(t.Context(), db, frozen); err != nil {
			t.Fatal(err)
		}
	}
	assertFrozen := func(action string, posts, deletes int) {
		t.Helper()
		if _, err := run(action, api, freshnessToken); !errors.Is(err, controller.ErrRedfishSubscriptionFrozen) {
			t.Fatalf("recovery allowed %s: %v", action, err)
		}
		assertCalls(posts, deletes)
	}
	setFrozen(true)
	assertFrozen("enable", 0, 0)
	_, err = db.ExecContext(t.Context(), `INSERT INTO cmp_redfish_event_subscriptions
		(tenant_id,account_id,project_id,remote_identity,destination_sha256,status,revision)
		VALUES ('lab',$1,'compute',$2,repeat('0',64),'creating',1)`, account, remote)
	var guard interface{ SQLState() string }
	if !errors.As(err, &guard) || guard.SQLState() != "PT409" {
		t.Fatalf("legacy subscription write bypassed the database recovery guard: %v", err)
	}
	setFrozen(false)
	recoverDuringPreflight.Store(true)
	assertFrozen("enable", 0, 0)
	if _, err := run("enable", api, freshnessToken); !provider.IsFailure(err, provider.OutcomeUnknown) {
		t.Fatalf("lost create reply yielded unexpected result: %v", err)
	}
	fixture.mu.Lock()
	fixture.hide = true
	fixture.mu.Unlock()
	assertStatus("enable", "creating")
	assertCalls(1, 0)
	fixture.mu.Lock()
	fixture.hide = false
	source, destination := fixture.source, fixture.destination
	fixture.mu.Unlock()
	setFrozen(true)
	assertStatus("status", "active")
	assertStatus("enable", "active")
	assertFrozen("disable", 1, 0)
	setFrozen(false)
	if source != remote || destination != api+base+"/inventory-events/redfish" {
		t.Fatal("subscription was not bound to its verified site and project destination")
	}
	if _, err := run("disable", "https://wrong.example.test", freshnessToken); !errors.Is(err, identity.ErrAccountConflict) {
		t.Fatalf("unexpected destination allowed subscription deletion: %v", err)
	}
	var queued controller.RedfishInventoryEventReceipt
	testsupport.DecodeProjectData(t, scheduleResponse(t, app, http.MethodPost, base+"/inventory-events/redfish", inventoryEventBridgeToken,
		"", `{"Events":[{"Context":"`+source+`","EventId":"after-enrollment","OriginOfCondition":{"@odata.id":"/redfish/v1/Systems/fixture"}}]}`, 202), &queued)
	if queued.ScheduleID != decodeSchedule(t, schedule).ID || queued.Accepted != 1 {
		t.Fatalf("enrolled subscription did not use the expected event plan: %+v", queued)
	}
	scheduleResponse(t, app, http.MethodPut, grant, freshnessToken, `"1"`, `{"active":false}`, 200)
	fixture.mu.Lock()
	fixture.weak = true
	fixture.mu.Unlock()
	if _, err := run("disable", api, freshnessToken); !provider.IsFailure(err, provider.PreconditionFailed) {
		t.Fatalf("unexpected weak ETag result: %v", err)
	}
	assertCalls(1, 0)
	fixture.mu.Lock()
	fixture.weak = false
	fixture.mu.Unlock()
	if _, err := run("disable", api, freshnessToken); !provider.IsFailure(err, provider.OutcomeUnknown) {
		t.Fatalf("lost delete reply yielded unexpected result: %v", err)
	}
	assertStatus("disable", "absent")
	assertStatus("status", "absent")
	assertCalls(1, 1)

	scheduleResponse(t, app, http.MethodPut, grant, freshnessToken, `"2"`, `{"active":true}`, 200)
	fixture.mu.Lock()
	fixture.rejectPost = true
	fixture.mu.Unlock()
	if _, err := run("enable", api, freshnessToken); !errors.Is(err, redfish.ErrSubscriptionRejected) {
		t.Fatalf("a definite provider rejection did not unlock a new attempt: %v", err)
	}
	assertStatus("status", "absent")
	assertStatus("enable", "active")
	assertCalls(3, 1)
	var transitions int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit WHERE action='redfish-event-subscription'
		AND (tenant_id,project_id,account_id)=('lab','compute',$1)`, account).Scan(&transitions); err != nil || transitions != 8 {
		t.Fatalf("unexpected subscription audit count %d: %v", transitions, err)
	}
	advanceCredentials := func() {
		t.Helper()
		scheduleResponse(t, app, http.MethodPatch, base, freshnessToken, redfishSubscriptionRevisionTag(profile.CredentialRevision),
			`{"action":"rotate","credential_ref":"`+ref+`"}`, 200)
		profile.CredentialRevision += 2
		profile.Password = "fixture-bmc-password-" + strconv.FormatInt(profile.CredentialRevision, 10)
		fixture.mu.Lock()
		fixture.password = profile.Password
		fixture.mu.Unlock()
		saveSubscriptionFixtureProfile(t, profilePath, profile)
		if err := cloud.RunRedfish(t.Context(), db, []string{"verify-redfish", "lab", account}, profilePath, nil); err != nil {
			t.Fatal(err)
		}
		scheduleResponse(t, app, http.MethodPatch, base, freshnessToken, redfishSubscriptionRevisionTag(profile.CredentialRevision),
			`{"action":"enable-bare-metal-power"}`, 200)
		profile.CredentialRevision++
		saveSubscriptionFixtureProfile(t, profilePath, profile)
	}
	checkManualSubscriptionRecovery(t, db, fixture, account, api, run, advanceCredentials)
}

func redfishSubscriptionRevisionTag(revision int64) string {
	return strconv.Quote(strconv.FormatInt(revision, 10))
}

func saveSubscriptionFixtureProfile(t *testing.T, path string, profile cloud.RedfishProfile) {
	t.Helper()
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}
