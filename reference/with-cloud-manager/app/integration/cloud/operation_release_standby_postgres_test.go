package cloudtest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/handlers/accounts"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceReleaseRolloutRejectsLaggingStandby(t *testing.T) {
	if os.Getenv("CLOUD_MANAGER_TEST_FAILOVER") != "1" {
		t.Skip("set CLOUD_MANAGER_TEST_FAILOVER=1 to run the PostgreSQL promotion drill")
	}
	ctx := t.Context()
	primary, standby, _ := newPITRClusters(t)
	source := primary.start(t)
	cloud := seedPITRPower(t, source)
	seedRolloutAuditReader(t, source)
	api := pitrAPI(t, source)
	setRollout := releaseRolloutEditor(t, api, cloud.provider, cloud.region)
	setRollout(`"0"`, "start")

	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloud.serve(t, w, r)
	}))
	defer remote.Close()
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	stop := startPITRWorker(t, source, pitrWorkerProfile(t, cloud), "dispatch", cloudFixtureTransport{endpoint, remote.Client().Transport})
	defer stop()
	var from, until time.Time
	if err := source.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&from); err != nil {
		t.Fatal(err)
	}
	accepted := submitPITRPower(t, api, cloud, "start", "release-standby")
	waitPITRDone(t, source, accepted.ID)
	stop()
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := operations.NewStore(source).Get(ctx, pitrServiceToken, scope, accepted.ID)
	if err != nil || op.Status != "succeeded" || cloud.writes.Load() != 1 {
		t.Fatalf("fixture operation did not succeed once: status = %q, error = %v", op.Status, err)
	}
	if err := source.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&until); err != nil {
		t.Fatal(err)
	}
	verify := func(t *testing.T, handler http.Handler, requireRollout bool, caseIssue, rolloutIssue string) {
		t.Helper()
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(models.BuildRevisionHeader, strings.Repeat("a", 40))
			handler.ServeHTTP(w, r)
		}))
		defer server.Close()
		args, evidence := operationReleaseFixture(t, server.URL, cloud.provider, op, from, until,
			operationReleaseFixtureOptions{RequireRollout: requireRollout})
		var out bytes.Buffer
		err := commands.RunOperationsClient(t.Context(), args, server.URL, pitrServiceToken,
			bytes.NewReader(evidence), &out, server.Client().Transport)
		var result struct {
			Passed bool `json:"passed"`
			Cases  []struct {
				Passed bool     `json:"passed"`
				Issues []string `json:"issues"`
			} `json:"cases"`
			Rollout struct {
				Issues []struct {
					Code string `json:"code"`
				} `json:"issues"`
			} `json:"rollout_coverage"`
		}
		passed := caseIssue == "" && rolloutIssue == ""
		if json.Unmarshal(out.Bytes(), &result) != nil || result.Passed != passed || (err == nil) != passed ||
			len(result.Cases) != 1 || result.Cases[0].Passed != (caseIssue == "") {
			t.Fatalf("release verification expected case %q and rollout %q, got %s, error = %v", caseIssue, rolloutIssue, &out, err)
		}
		if caseIssue != "" && (len(result.Cases[0].Issues) != 1 || result.Cases[0].Issues[0] != caseIssue) {
			t.Fatalf("release verification missing case issue %q: %s", caseIssue, &out)
		}
		if rolloutIssue != "" && (len(result.Rollout.Issues) != 1 || result.Rollout.Issues[0].Code != rolloutIssue) {
			t.Fatalf("release verification missing rollout issue %q: %s", rolloutIssue, &out)
		}
	}
	verify(t, api, true, "", "")

	replica := startCloudFailoverReplica(t, primary, standby, "rollout_evidence")
	replicaAPI, err := routers.NewAPI(replica, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	pauseArchiveWitness(t, replica)
	pitrExec(t, source, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
		WHERE (tenant_id,account_id)=('tenant',$1)`, cloud.provider)

	const accountRevision = `SELECT credential_revision FROM cmp_cloud_accounts WHERE (tenant_id,account_id)=('tenant',$1)`
	var stale int64
	if err := replica.QueryRowContext(ctx, accountRevision, cloud.provider).Scan(&stale); err != nil || stale != 1 {
		t.Fatalf("standby did not retain the old credential revision: %d, %v", stale, err)
	}
	t.Run("signed release", func(t *testing.T) {
		res := freshnessRequest(t, replicaAPI, rolloutProject+"/operation-rollout", pitrServiceToken)
		requireFreshnessStatus(t, res, http.StatusServiceUnavailable)
		verify(t, replicaAPI, true, "provider_scope_unverified", "rollout_snapshot_unverified")
	})
	operationPath := rolloutProject + "/operations/" + op.ID
	for _, tc := range []struct{ name, path, issue string }{
		{"standby latency", rolloutProject + "/operation-latency", "provider_scope_unverified"},
		{"standby detail", operationPath, "operation_unverified"},
		{"standby events", operationPath + "/events", "terminal_event_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mixed := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == tc.path {
					replicaAPI.ServeHTTP(w, r)
					return
				}
				api.ServeHTTP(w, r)
			})
			verify(t, mixed, false, tc.issue, "")
		})
	}
	res := freshnessRequest(t, replicaAPI, operationPath+"/events/stream", pitrServiceToken)
	requireFreshnessStatus(t, res, http.StatusServiceUnavailable)
	readReceipt := func(handler http.Handler, status int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequestWithContext(ctx, http.MethodGet, rolloutProject+"/operations/by-idempotency-key", nil)
		request.Header.Set("Authorization", "Bearer "+pitrServiceToken)
		request.Header.Set("Idempotency-Key", "release-standby")
		result := httptest.NewRecorder()
		handler.ServeHTTP(result, request)
		requireFreshnessStatus(t, result, status)
		return result
	}
	readReceipt(replicaAPI, http.StatusServiceUnavailable)
	t.Run("preflight binding", func(t *testing.T) {
		route := rolloutProject + "/" + accounts.PreflightBindingsPath + "?account=" + url.QueryEscape(cloud.provider)
		res := freshnessRequest(t, replicaAPI, route, pitrServiceToken)
		requireFreshnessStatus(t, res, http.StatusServiceUnavailable)
		manifest := fmt.Sprintf(`{"version":3,"tenant":"tenant","project":"project","cases":[{"name":"instances",
			"provider":%q,"account":%q,"credential_ref":"fixture/pitr","expected_identity":%q,
			"region":%q,"kind":"instance","minimum_objects":1,"max_requests":2}]}`,
			cloud.provider, cloud.provider, cloud.account, cloud.region)
		var out bytes.Buffer
		err := commands.RunProjectCloudPreflight(t.Context(), identity.NewAccountAdmin(replica), scope, pitrServiceToken,
			func(string) string {
				t.Error("preflight tried to read credentials after the standby check")
				return ""
			}, strings.NewReader(manifest), &out, nil)
		var result struct {
			Passed       bool              `json:"passed"`
			Cases        []json.RawMessage `json:"cases"`
			BindingIssue string            `json:"binding_issue"`
		}
		if json.Unmarshal(out.Bytes(), &result) != nil || err == nil || result.Passed ||
			len(result.Cases) != 0 || result.BindingIssue != "account_binding_unverified" {
			t.Fatalf("unexpected standby preflight result: %s, error = %v", &out, err)
		}
	})

	pitrExec(t, replica, "SELECT pg_wal_replay_resume()")
	pitrWait(t, "credential rotation replay", func(ctx context.Context) (bool, error) {
		var revision int64
		err := replica.QueryRowContext(ctx, accountRevision, cloud.provider).Scan(&revision)
		return revision == 2, err
	})
	pitrCommand(t, "pg_ctl", "-D", primary.data, "-m", "fast", "-w", "stop")
	assertCloudPrimaryStopped(t, primary)
	pitrCommand(t, "pg_ctl", "-D", standby.data, "-w", "-t", "20", "promote")
	result := readReceipt(replicaAPI, http.StatusOK)
	var receipt struct{ Data operations.AdmissionReceipt }
	if err := json.Unmarshal(result.Body.Bytes(), &receipt); err != nil || receipt.Data.ID != accepted.ID || receipt.Data.Status != "succeeded" {
		t.Fatalf("promoted primary returned an unexpected admission receipt: %s, error = %v", result.Body, err)
	}
	verify(t, replicaAPI, true, "", "rollout_revision_unverified")
	bindings, err := identity.NewAccountAdmin(replica).ReadCloudAccountBindings(ctx, pitrServiceToken, scope, []string{cloud.provider})
	if err != nil || bindings.Accounts[cloud.provider].Revision != 2 {
		t.Fatalf("promoted primary did not supply the current credential revision: %v", err)
	}
	res = freshnessRequest(t, replicaAPI, rolloutProject+"/"+accounts.PreflightBindingsPath+"?account="+url.QueryEscape(cloud.provider), pitrServiceToken)
	requireFreshnessStatus(t, res, http.StatusOK)
	var evidence struct {
		Data identity.ProjectAccountBindingEvidence
	}
	if err := json.Unmarshal(res.Body.Bytes(), &evidence); err != nil || len(evidence.Data.Accounts) != 1 ||
		evidence.Data.Accounts[0].CredentialRevision != 2 || evidence.Data.Accounts[0].BindingFingerprint != bindings.Accounts[cloud.provider].Fingerprint() {
		t.Fatalf("promoted primary did not issue fresh binding evidence: %s, %v", res.Body, err)
	}
}
