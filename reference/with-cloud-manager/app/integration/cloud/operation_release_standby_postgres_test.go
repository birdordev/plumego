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
	verify := func(t *testing.T, handler http.Handler, issue string) {
		t.Helper()
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(models.BuildRevisionHeader, strings.Repeat("a", 40))
			handler.ServeHTTP(w, r)
		}))
		defer server.Close()
		args, evidence := operationReleaseFixture(t, server.URL, cloud.provider, op, from, until,
			operationReleaseFixtureOptions{RequireRollout: true})
		var out bytes.Buffer
		err := commands.RunOperationsClient(t.Context(), args, server.URL, pitrServiceToken,
			bytes.NewReader(evidence), &out, server.Client().Transport)
		var result struct {
			Passed bool `json:"passed"`
			Cases  []struct {
				Passed bool `json:"passed"`
			} `json:"cases"`
			Rollout struct {
				Issues []struct {
					Code string `json:"code"`
				} `json:"issues"`
			} `json:"rollout_coverage"`
		}
		passed := issue == ""
		if json.Unmarshal(out.Bytes(), &result) != nil || result.Passed != passed || (err == nil) != passed ||
			len(result.Cases) != 1 || !result.Cases[0].Passed {
			t.Fatalf("release verification expected %q, got %s, error = %v", issue, &out, err)
		}
		if !passed && (len(result.Rollout.Issues) != 1 || result.Rollout.Issues[0].Code != issue) {
			t.Fatalf("release verification missing %q: %s", issue, &out)
		}
	}
	verify(t, api, "")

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
		verify(t, replicaAPI, "rollout_snapshot_unverified")
	})
	t.Run("preflight binding", func(t *testing.T) {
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
	verify(t, replicaAPI, "rollout_revision_unverified")
	bindings, err := identity.NewAccountAdmin(replica).ReadCloudAccountBindings(ctx, pitrServiceToken, scope, []string{cloud.provider})
	if err != nil || bindings.Accounts[cloud.provider].Revision != 2 {
		t.Fatalf("promoted primary did not supply the current credential revision: %v", err)
	}
}
