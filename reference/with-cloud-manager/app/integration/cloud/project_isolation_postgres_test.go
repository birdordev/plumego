package cloudtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/commands"
	consolehttp "with-cloud-manager/app/handlers/console"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/nativeconsole"
	"with-cloud-manager/internal/operations"
)

type projectIsolationTargetFixture struct {
	Tenant       string `json:"tenant"`
	Project      string `json:"project"`
	Account      string `json:"account"`
	Region       string `json:"region"`
	Instance     string `json:"instance"`
	Operation    string `json:"operation"`
	Batch        string `json:"batch"`
	ConsoleGrant string `json:"console_grant"`
}

type projectIsolationReportFixture struct {
	Passed   bool   `json:"passed"`
	Revision string `json:"api_revision"`
	Results  []struct {
		Tenant   string `json:"tenant"`
		Probe    string `json:"probe"`
		Surface  string `json:"surface"`
		Revision string `json:"api_revision"`
		Issue    string `json:"issue"`
		Status   int    `json:"status"`
		Passed   bool   `json:"passed"`
	} `json:"results"`
	SHA256 string `json:"manifest_sha256"`
}

func TestAcceptanceTargetProjectIsolation(t *testing.T) {
	db, _, _ := setupAccountInventory(t)
	pki := testsupport.NewConsolePKI(t, "fixture-gateway.example")
	api, err := routers.NewAPI(db, "", &consolehttp.ConsoleConfig{
		Origin: "https://accounts.example.test", CertFile: pki.CertFile, KeyFile: pki.KeyFile,
		NativeConnect: func(context.Context, nativeconsole.Session) (*url.URL, error) {
			t.Error("read-only isolation check attempted native console transport")
			return nil, errors.New("unexpected native connection")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	const peer = "fixture-peer-project-isolation-token"
	peerHash := sha256.Sum256([]byte(peer))
	pitrExec(t, db, `INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES ('foreign','admin','service','fixture','admin');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('foreign','source','admin','admin');`)
	pitrExec(t, db, `INSERT INTO cmp_service_tokens (token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'foreign','admin',now()+interval '10 minutes')`, peerHash[:])
	targets := []projectIsolationTargetFixture{
		{Tenant: "tenant", Project: "source", Account: "tc", Region: "ap-guangzhou", Instance: "ins-isolation-one"},
		{Tenant: "foreign", Project: "source", Account: "tc", Region: "ap-guangzhou", Instance: "ins-isolation-two"},
	}
	seedProjectIsolationTarget(t, db, api, &targets[0], inventoryAdminToken, "100000000001")
	seedProjectIsolationTarget(t, db, api, &targets[1], peer, "100000000002")
	var redirectDestination atomic.Int32
	var fault atomic.Value
	revision := strings.Repeat("a", 40)
	proxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, revision)
		if r.Method != http.MethodGet {
			t.Error("isolation check sent a write request")
		}
		if r.URL.Path == "/redirect-destination" {
			redirectDestination.Add(1)
			w.WriteHeader(http.StatusOK)
			return
		}
		if fault.Load() == "mixed_inventory" && r.URL.Path == "/v1/tenants/tenant/projects/source/assets" && r.URL.Query().Get("q") == "" &&
			r.Header.Get("Authorization") == "Bearer "+inventoryAdminToken {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"items":[{"account":"tc","region":"ap-guangzhou","kind":"instance","id":"ins-isolation-one"},{"account":"tc","region":"ap-guangzhou","kind":"instance","id":"ins-isolation-two"}]}}`))
			return
		}
		if r.URL.Path == "/v1/tenants/foreign/projects/source/assets/export" && r.Header.Get("Authorization") == "Bearer "+inventoryAdminToken {
			switch fault.Load() {
			case "leak":
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":{"code":"FORBIDDEN","type":"forbidden","category":"auth_error","message":"project access is unavailable","details":{"private":"fixture-private-csv"}}}`))
				return
			case "redirect":
				http.Redirect(w, r, "/redirect-destination", http.StatusFound)
				return
			case "stale_revision":
				w.Header().Set(models.BuildRevisionHeader, strings.Repeat("b", 40))
			case "duplicate_revision":
				w.Header().Add(models.BuildRevisionHeader, revision)
			case "missing_revision":
				w.Header().Del(models.BuildRevisionHeader)
			}
		}
		api.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)
	raw, err := json.Marshal(map[string]any{"version": 1, "api_base": proxy.URL, "api_revision": revision, "targets": targets})
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	for _, scenario := range []string{"clean", "leak", "redirect", "mixed_inventory", "stale_revision", "duplicate_revision", "missing_revision"} {
		t.Run(scenario, func(t *testing.T) {
			fault.Store(scenario)
			var out bytes.Buffer
			err := commands.RunProjectIsolation(t.Context(), nil, proxy.URL, inventoryAdminToken, peer, bytes.NewReader(raw), &out, proxy.Client().Transport)
			var result projectIsolationReportFixture
			want := scenario == "clean"
			if decodeErr := json.Unmarshal(out.Bytes(), &result); decodeErr != nil || (err == nil) != want || result.Passed != want || len(result.Results) != 48 {
				t.Fatalf("unexpected verification outcome: %v %v %s", err, decodeErr, out.Bytes())
			}
			if result.Revision != revision || result.SHA256 != hex.EncodeToString(digest[:]) || strings.Contains(out.String(), inventoryAdminToken) || strings.Contains(out.String(), peer) ||
				strings.Contains(out.String(), targets[0].Instance) || strings.Contains(out.String(), "fixture-private-csv") || redirectDestination.Load() != 0 {
				t.Fatal("verification lost its binding, returned private data, or followed a redirect")
			}
			streamWitnesses, failed := 0, 0
			for _, probe := range result.Results {
				buildFault := strings.HasSuffix(scenario, "_revision") && probe.Tenant == "foreign" && probe.Surface == "asset_export" && probe.Probe == "foreign_token"
				injected := buildFault || (scenario == "leak" || scenario == "redirect") && probe.Tenant == "foreign" && probe.Surface == "asset_export" && probe.Probe == "foreign_token"
				injected = injected || (scenario == "mixed_inventory" && probe.Tenant == "tenant" && probe.Surface == "asset_list" && probe.Probe == "own")
				if probe.Passed == injected {
					t.Fatalf("misclassified probe: %+v", probe)
				}
				if (probe.Issue == "api_revision_unverified") != buildFault || (!buildFault && probe.Revision != revision) {
					t.Fatalf("misclassified build revision: %+v", probe)
				}
				if probe.Probe == "own" && probe.Surface == "operation_stream" && probe.Passed {
					streamWitnesses++
				}
				if !probe.Passed {
					failed++
				}
			}
			if streamWitnesses != 2 || (failed == 0) != want {
				t.Fatal("missing positive SSE witness or injected failure")
			}
		})
	}
}

func seedProjectIsolationTarget(t *testing.T, db *sql.DB, api http.Handler, target *projectIsolationTargetFixture, token, remoteIdentity string) {
	t.Helper()
	pitrExec(t, db, `UPDATE cmp_cloud_accounts SET mode='write_enabled',remote_identity=$3 WHERE (tenant_id,account_id)=($1,$2)`, target.Tenant, target.Account, remoteIdentity)
	pitrExec(t, db, `WITH scope AS (
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		SELECT tenant_id,account_id,$3,'instance',credential_revision,now() FROM cmp_cloud_accounts
		WHERE (tenant_id,account_id)=($1,$2) RETURNING scope_id)
		INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,$4,'isolation-witness','stopped',1 FROM scope`, target.Tenant, target.Account, target.Region, target.Instance)
	base := "/v1/tenants/" + target.Tenant + "/projects/" + target.Project
	var assets inventory.Assets
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, base+"/assets?kind=instance", token, "", "", http.StatusOK), &assets)
	if len(assets.Items) != 1 {
		t.Fatal("target inventory did not contain its witness")
	}
	input := operations.BatchInput{Items: []operations.BatchItem{{Input: operations.Input{
		Account: target.Account, Region: target.Region, AssetID: target.Instance, Action: "start"}, Revision: assets.Items[0].OwnershipRevision}}}
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, base+"/operation-batches", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "isolation-fixture-batch")
	response := httptest.NewRecorder()
	api.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("target batch not accepted: %d %s", response.Code, response.Body)
	}
	var batch operations.BatchReceipt
	testsupport.DecodeProjectData(t, response, &batch)
	if len(batch.Operations) != 1 {
		t.Fatal("target batch did not contain its operation")
	}
	target.Batch, target.Operation = batch.ID, batch.Operations[0].ID
	err = db.QueryRowContext(t.Context(), `INSERT INTO cmp_instance_console_grants(tenant_id,project_id,requester_id,
		account_id,region,scope_id,asset_id,purpose,idempotency_key,asset_revision,credential_revision,requester_revision,provider)
		SELECT s.tenant_id,$2,'admin',s.account_id,s.region,s.scope_id,$5,'maintenance','isolation-fixture',s.credential_revision,s.credential_revision,1,'tencent-cvm'
		FROM cmp_inventory_scopes AS s WHERE (s.tenant_id,s.account_id,s.region,s.kind)=($1,$3,$4,'instance')
		RETURNING grant_id::text`, target.Tenant, target.Project, target.Account, target.Region, target.Instance).Scan(&target.ConsoleGrant)
	if err != nil {
		t.Fatal(err)
	}
}
