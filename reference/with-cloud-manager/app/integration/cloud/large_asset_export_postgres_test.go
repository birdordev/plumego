package cloudtest

import (
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/birdordev/plumego/x/openapi"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
)

const largeAssetToken = "fixture-large-assets-project-reader"
const largeAssetProject = "/v1/tenants/tenant/projects/home/assets"

func TestAcceptanceLargeProjectAssetExport(t *testing.T) {
	db := seedLargeAssetExport(t, 100_001)
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, token string, want int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, path, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		out := httptest.NewRecorder()
		app.ServeHTTP(out, request)
		if out.Code != want {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, out.Code, want, out.Body)
		}
		return out
	}
	const large = largeAssetProject + "/export-large"
	do(http.MethodGet, largeAssetProject+"/export", largeAssetToken, http.StatusUnprocessableEntity)
	do(http.MethodGet, large+"?cursor=unsupported", largeAssetToken, http.StatusBadRequest)
	do(http.MethodGet, large+"?kind=instance&kind=volume", largeAssetToken, http.StatusBadRequest)
	do(http.MethodGet, strings.Replace(large, "/tenants/tenant/", "/tenants/foreign/", 1), largeAssetToken, http.StatusForbidden)
	do(http.MethodGet, large, "wrong-test-token", http.StatusUnauthorized)
	if head := do(http.MethodHead, large, largeAssetToken, http.StatusOK); head.Body.Len() != 0 || head.Header().Get(models.AssetExportSHA256) != "" {
		t.Fatal("HEAD materialized a bulk export")
	}
	contract := do(http.MethodGet, "/openapi.json", largeAssetToken, http.StatusOK)
	var spec openapi.Document
	if err := json.Unmarshal(contract.Body.Bytes(), &spec); err != nil {
		t.Fatal(err)
	}
	op := spec.Paths["/v1/tenants/{tenant}/projects/{project}/assets/export-large"].Get
	if op == nil || op.OperationID != "exportLargeProjectAssets" || op.Responses["200"].Content["text/csv"].Schema.Type != "string" {
		t.Fatal("strict OpenAPI omitted the large export")
	}
	filters := "?account=shared&kind=instance&q=id-000001"
	small := do(http.MethodGet, largeAssetProject+"/export"+filters, largeAssetToken, http.StatusOK)
	big := do(http.MethodGet, large+filters, largeAssetToken, http.StatusOK)
	if small.Body.String() != big.Body.String() || !strings.Contains(big.Body.String(), "'=fixture formula") ||
		big.Header().Get(models.AssetExportRows) != "1" || big.Header().Get("Cache-Control") != "no-store, no-transform" {
		t.Fatalf("large route disagreed with existing CSV projection: %s", big.Body)
	}
	server := httptest.NewTLSServer(app)
	defer server.Close()
	name := filepath.Join(t.TempDir(), "assets.csv")
	args := []string{"export-large", "tenant", "home", "--output", name}
	if err := commands.RunAssetsClient(t.Context(), args, server.URL, largeAssetToken, io.Discard, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	})
	reader := csv.NewReader(file)
	reader.ReuseRecord = true
	header, err := reader.Read()
	if err != nil || !slices.Equal(header, []string{"account", "region", "kind", "id", "name", "status", "inventory_state", "observed_at", "last_full_sync"}) {
		t.Fatalf("unexpected CSV columns: %v %v", header, err)
	}
	last := ""
	for range 100_000 {
		row, err := reader.Read()
		if err != nil || row[0] != "shared" || row[3] <= last || row[3] == "id-000002" {
			t.Fatalf("export lost ordering or crossed explicit ownership: %v %v", row, err)
		}
		last = row[3]
	}
	if _, err := reader.Read(); !errors.Is(err, io.EOF) || last != "id-100001" {
		t.Fatalf("export did not finish at the expected row: %s %v", last, err)
	}
}

func TestAcceptanceLargeAssetExportUsesOneSnapshotAndRechecksGrants(t *testing.T) {
	db := seedLargeAssetExport(t, 2_005)
	store := inventory.NewStore(db)
	q := inventory.Query{Tenant: "tenant", Project: "home", Account: "shared", Limit: 50}
	pages := 0
	count, err := store.BuildAssetExport(t.Context(), largeAssetToken, q, nil, func(items []inventory.Asset) error {
		pages++
		if pages == 1 {
			_, err := db.ExecContext(t.Context(), `UPDATE cmp_inventory_objects SET name='after snapshot'
				WHERE external_id='id-002005' AND scope_id=(SELECT scope_id FROM cmp_inventory_scopes WHERE tenant_id='tenant' AND account_id='shared')`)
			return err
		}
		if items[len(items)-1].Name == "after snapshot" {
			t.Error("export observed a change committed after its first page")
		}
		return nil
	})
	if err != nil || count != 2_004 || pages != 3 {
		t.Fatalf("unexpected export snapshot: %d rows over %d pages, %v", count, pages, err)
	}
	pages = 0
	count, err = store.BuildAssetExport(t.Context(), largeAssetToken, q, nil, func(_ []inventory.Asset) error {
		pages++
		if pages != 1 {
			return nil
		}
		_, err := db.ExecContext(t.Context(), `DELETE FROM cmp_cloud_account_grants WHERE (tenant_id,account_id,project_id)=('tenant','shared','home')`)
		return err
	})
	if !errors.Is(err, identity.ErrForbidden) || count != 0 {
		t.Fatalf("a revoked grant still published a staged snapshot: %d %v", count, err)
	}
}

func seedLargeAssetExport(t *testing.T, count int) *sql.DB {
	t.Helper()
	db := dbtest.Open(t)
	ctx := t.Context()
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_tenants VALUES ('tenant'),('foreign');
		INSERT INTO cmp_projects(tenant_id,project_id) VALUES ('tenant','home'),('tenant','other'),('foreign','home');
		INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject) VALUES ('tenant','reader','service','local','reader');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES ('tenant','home','reader','viewer');
		INSERT INTO cmp_cloud_accounts(tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode) VALUES
			('tenant','shared','other','tencent-cvm','account-1','profile/1','read_only'),
			('tenant','private','other','alibaba-ecs','account-2','profile/2','read_only'),
			('foreign','shared','home','huawei-ecs','account-3','profile/3','read_only');
		INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','shared','home');
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until,completed_at)
			SELECT tenant_id,account_id,'region','instance',credential_revision,now(),now() FROM cmp_cloud_accounts;
		INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
			SELECT scope_id,'private','must never appear','running',1 FROM cmp_inventory_scopes WHERE (tenant_id,account_id)<>('tenant','shared');`)
	exec(`INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,'id-'||lpad(n::text,6,'0'),CASE WHEN n=1 THEN '=fixture formula' ELSE 'fixture name' END,'running',1
		FROM cmp_inventory_scopes CROSS JOIN generate_series(1,$1::int) AS n WHERE (tenant_id,account_id)=('tenant','shared')`, count)
	exec(`INSERT INTO cmp_asset_ownership(tenant_id,scope_id,external_id,project_id,revision)
		SELECT tenant_id,scope_id,'id-000002','other',2 FROM cmp_inventory_scopes WHERE (tenant_id,account_id)=('tenant','shared')`)
	hash := sha256.Sum256([]byte(largeAssetToken))
	exec(`INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','reader',now()+interval '10 minutes')`, hash[:])
	return db
}
