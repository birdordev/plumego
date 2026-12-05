package commands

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
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/handlers/accounts"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceReleasePlanWithCollectedPreflight(t *testing.T) {
	const token = "private-collected-preflight-test-token"
	ctx, db := t.Context(), dbtest.Open(t)
	for _, migrate := range []func(context.Context, *sql.DB) error{
		identity.Migrate, inventory.Migrate, identity.MigrateServiceTokens, controller.Migrate, identity.MigrateAccounts, operations.Migrate,
	} {
		if err := migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_tenants VALUES ('lab');
		INSERT INTO cmp_projects VALUES ('lab','compute');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES ('lab','viewer','service','fixture','viewer');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('lab','compute','viewer','viewer')`)
	tokenHash := sha256.Sum256([]byte(token))
	exec(`INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'lab','viewer',statement_timestamp()+interval '10 minutes')`, tokenHash[:])

	f := newReleasePlanFixture(t)
	scope := identity.Scope{Tenant: f.policy.Tenant, Project: f.policy.Project}
	f.policy.From, f.policy.RequireRolloutPreflightCoverage = time.Now().UTC().Truncate(time.Microsecond).Add(-time.Minute), true
	minimum := 1
	entries := []cloudPreflightCase{
		{CredentialRef: "private-tc", ExpectedIdentity: "100000000001", MaxRequests: 2},
		{CredentialRef: "private-ali", ExpectedIdentity: "100000000002", MaxRequests: 3},
		{CredentialRef: "private-hw", ExpectedIdentity: preflightFixtureDomain + ":" + preflightFixtureProject, MaxRequests: 2},
	}
	legacy := preflightFixtureProfiles(t)
	profiles := make(map[string]string, len(entries))
	for i, c := range f.policy.Cases {
		f.policy.Cases[i].ExpectedResourceKind = provider.Instance
		entry := &entries[i]
		entry.Name, entry.Provider, entry.Account, entry.Region = c.Name, c.Provider, c.Account, c.Region
		entry.Kind, entry.MinimumObjects = provider.Instance, &minimum
		profiles[entry.CredentialRef] = versionedPreflightFixtureProfile(t, legacy(preflightProfileEnv(entry.Provider)), 1)
		exec(`INSERT INTO cmp_cloud_accounts (tenant_id,project_id,account_id,provider,remote_identity,credential_ref,mode,credential_revision)
			VALUES ('lab','compute',$1,$2,$3,$4,'write_enabled',1)`, entry.Account, entry.Provider, entry.ExpectedIdentity, entry.CredentialRef)
		exec(`INSERT INTO cmp_account_operation_rollouts (tenant_id,account_id,revision,rules)
			VALUES ('lab',$1,1,jsonb_build_array(jsonb_build_object('region',$2::text,'action',$3::text)))`, c.Account, c.Region, c.Action)
	}
	_, site, siteProfile := newSitePreflightFixture(t, provider.VSphere, "")
	site.Account = "site-vmware"
	profiles[site.CredentialRef] = siteProfile
	exec(`INSERT INTO cmp_cloud_accounts (tenant_id,project_id,account_id,provider,remote_identity,credential_ref,mode,credential_revision)
		VALUES ('lab','compute',$1,$2,$3,$4,'read_only',1)`, site.Account, site.Provider, site.ExpectedIdentity, site.CredentialRef)
	// 站点模拟服务器使用独立的 TLS 信任链，因此单独采集站点用例。
	siteManifest := marshalReleasePreflightFixture(t, cloudPreflightManifest{Version: 3, Tenant: scope.Tenant, Project: scope.Project, Cases: []cloudPreflightCase{site}})
	var siteResult bytes.Buffer
	if err := RunProjectCloudPreflight(ctx, identity.NewAccountAdmin(db), scope, token, preflightControllerProfiles(t, profiles),
		bytes.NewReader(siteManifest), &siteResult, nil); err != nil {
		t.Fatalf("site preflight collection failed: %s %v", &siteResult, err)
	}
	var siteReport cloudPreflightReport
	if err := json.Unmarshal(siteResult.Bytes(), &siteReport); err != nil {
		t.Fatal(err)
	}
	siteReport.BuildRevision = f.policy.Revision
	siteEvidence := marshalReleasePreflightFixture(t, siteReport)
	siteBatch := releaseCloudPreflightArchive{Name: "site", Manifest: releaseArtifact{Path: "site-manifest.json", SHA256: releaseSHA256(siteManifest)},
		Report: releaseArtifact{Path: "site-report.json", SHA256: releaseSHA256(siteEvidence)}}
	writeReleaseFixture(t, f.root, siteBatch.Manifest.Path, siteManifest)
	writeReleaseFixture(t, f.root, siteBatch.Report.Path, siteEvidence)
	manifest := marshalReleasePreflightFixture(t, cloudPreflightManifest{Version: 3, Tenant: scope.Tenant, Project: scope.Project, Cases: entries})
	var result bytes.Buffer
	if err := RunProjectCloudPreflight(ctx, identity.NewAccountAdmin(db), scope, token,
		preflightControllerProfiles(t, profiles), bytes.NewReader(manifest), &result, preflightFixtureTransport(t, "", nil)); err != nil {
		t.Fatalf("preflight collection failed: %s %v", result.String(), err)
	}
	var collected cloudPreflightReport
	if err := json.Unmarshal(result.Bytes(), &collected); err != nil {
		t.Fatal(err)
	}
	// 测试构建使用固定候选版本，时间和绑定由 PostgreSQL 及实际预检命令生成。
	collected.BuildRevision = f.policy.Revision
	reportBytes := marshalReleasePreflightFixture(t, collected)
	batch := releaseCloudPreflightArchive{Name: "collected", Manifest: releaseArtifact{Path: "manifest.json", SHA256: releaseSHA256(manifest)},
		Report: releaseArtifact{Path: "report.json", SHA256: releaseSHA256(reportBytes)}}
	writeReleaseFixture(t, f.root, batch.Manifest.Path, manifest)
	writeReleaseFixture(t, f.root, batch.Report.Path, reportBytes)
	f.policy.CloudPreflight = []releaseCloudPreflightPolicy{
		{Name: batch.Name, ManifestSHA256: batch.Manifest.SHA256},
		{Name: siteBatch.Name, ManifestSHA256: siteBatch.Manifest.SHA256},
	}
	revision := f.policy.Revision
	var siteReads atomic.Int32
	var rotateSiteAfterRead atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("unexpected preflight verification request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var snapshot any
		var err error
		switch r.URL.Path {
		case "/v1/tenants/lab/projects/compute/operation-rollout":
			snapshot, err = operations.NewStore(db).ProjectRollout(r.Context(), token, scope)
		case "/v1/tenants/lab/projects/compute/" + accounts.PreflightBindingsPath:
			requested := r.URL.Query()["account"]
			if !slices.Equal(requested, []string{site.Account}) {
				t.Errorf("unexpected preflight accounts: %v", requested)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			snapshot, err = identity.NewAccountAdmin(db).ReadAccountBindingEvidence(r.Context(), token, scope, requested)
			siteReads.Add(1)
			if err == nil && rotateSiteAfterRead.Swap(false) {
				_, err = db.ExecContext(r.Context(), `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
					WHERE tenant_id=$1 AND account_id=$2`, scope.Tenant, site.Account)
			}
		default:
			t.Errorf("unexpected preflight request path: %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err != nil {
			t.Errorf("primary rollout snapshot: %v", err)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set(models.BuildRevisionHeader, revision)
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"data": snapshot}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	public, _ := fixtureReceiptLossWitnessKey(t)
	f.policy.APIBase, f.policy.ReviewerPublicKey = server.URL, hex.EncodeToString(public)
	policy := marshalReleasePreflightFixture(t, f.policy)
	index := releasePlanPreflightIndex{Version: 1, PolicySHA256: releaseSHA256(policy), CloudPreflight: []releaseCloudPreflightArchive{batch, siteBatch}}
	policyFile := writeReleaseFixture(t, f.root, "policy.json", policy)
	indexFile := writeReleaseFixture(t, f.root, "index.json", marshalReleasePreflightFixture(t, index))
	args := []string{"check-release-plan", "lab", "compute", "--policy", policyFile, "--preflight-index", indexFile, "--artifacts", f.root}
	var out bytes.Buffer
	if err := RunOperationsClient(ctx, args, server.URL, token, nil, &out, server.Client().Transport); err != nil ||
		!strings.Contains(out.String(), `"rollout_preflight_verified":true`) || siteReads.Load() != 2 {
		t.Fatalf("collected preflight rejected: %s %v", out.String(), err)
	}
	out.Reset()
	siteReads.Store(0)
	rotateSiteAfterRead.Store(true)
	if err := RunOperationsClient(ctx, args, server.URL, token, nil, &out, server.Client().Transport); err == nil ||
		!strings.Contains(out.String(), `"rollout_preflight_verified":false`) ||
		!strings.Contains(out.String(), "cloud_preflight_binding_snapshot_changed") || siteReads.Load() != 2 {
		t.Fatalf("changed site account passed final plan check: %s %v", out.String(), err)
	}
	exec(`UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1 WHERE tenant_id='lab'`)
	out.Reset()
	if err := RunOperationsClient(ctx, args, server.URL, token, nil, &out, server.Client().Transport); err == nil ||
		!strings.Contains(out.String(), "cloud_preflight_account_bindings_unverified") {
		t.Fatalf("preflight was not invalidated by credential rotation: %s %v", out.String(), err)
	}
	checkPriorityCloudStaleProfiles(t, db, scope, token, manifest, entries, profiles)
}

func checkPriorityCloudStaleProfiles(t *testing.T, db *sql.DB, scope identity.Scope, token string, manifest []byte, entries []cloudPreflightCase, profiles map[string]string) {
	t.Helper()
	requests := 0
	transport := preflightFixtureTransport(t, "", &requests)
	var reportJSON bytes.Buffer
	err := RunProjectCloudPreflight(t.Context(), identity.NewAccountAdmin(db), scope, token, preflightControllerProfiles(t, profiles),
		bytes.NewReader(manifest), &reportJSON, transport)
	var report cloudPreflightReport
	if parseErr := json.Unmarshal(reportJSON.Bytes(), &report); err == nil || parseErr != nil || report.Passed ||
		report.Binding != nil || len(report.Cases) != len(entries) {
		t.Fatalf("old profiles produced a current report: %+v, run error %v, decode error %v", report, err, parseErr)
	}
	for i, entry := range entries {
		if result := report.Cases[i]; result.Issue != "profile_revision_mismatch" || result.Requests != 0 || result.ProfileRevision != 0 {
			t.Fatalf("old profile was used for %s: %+v", entry.Provider, result)
		}
		binding, err := identity.NewStore(db).CloudAccountBinding(t.Context(), scope.Tenant, entry.Account)
		if err != nil {
			t.Fatal(err)
		}
		path := profiles[entry.CredentialRef]
		if _, err := cloud.ConnectPublicCloudOperator(t.Context(), binding, path, transport); !errors.Is(err, identity.ErrForbidden) {
			t.Fatalf("worker accepted a stale profile for %s: %v", entry.Provider, err)
		}
		profiles[entry.CredentialRef] = versionedPreflightFixtureProfile(t, path, binding.Revision)
	}
	if requests != 0 {
		t.Fatalf("stale profiles contacted the provider %d times", requests)
	}
	reportJSON.Reset()
	if err := RunProjectCloudPreflight(t.Context(), identity.NewAccountAdmin(db), scope, token, preflightControllerProfiles(t, profiles),
		bytes.NewReader(manifest), &reportJSON, transport); err != nil {
		t.Fatalf("current profiles could not recover preflight: %v", err)
	}
}
