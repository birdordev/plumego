package commands

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/handlers/accounts"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceSignedRedfishInventoryPreflight(t *testing.T) {
	const siteToken = "private-redfish-preflight-test-token"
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
		INSERT INTO cmp_projects VALUES ('lab','compute'),('lab','facilities');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES ('lab','viewer','service','fixture','viewer');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('lab','compute','viewer','viewer')`)
	tokenHash := sha256.Sum256([]byte(siteToken))
	exec(`INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'lab','viewer',statement_timestamp()+interval '10 minutes')`, tokenHash[:])

	_, entry, source := newSitePreflightFixture(t, provider.Redfish, "")
	entry.Account = "rack"
	var profile cloud.RedfishProfile
	if err := cloud.LoadPrivateProfile(source, &profile); err != nil {
		t.Fatal(err)
	}
	profile.CredentialRevision = 2
	profilePath := writeReleaseFixture(t, t.TempDir(), "redfish.json", marshalReleasePreflightFixture(t, profile))
	exec(`INSERT INTO cmp_cloud_accounts (tenant_id,project_id,account_id,provider,remote_identity,credential_ref,mode,credential_revision)
		VALUES ('lab','facilities',$1,$2,$3,$4,'read_only',2)`, entry.Account, entry.Provider, entry.ExpectedIdentity, entry.CredentialRef)
	exec(`INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('lab','rack','compute')`)

	scope := identity.Scope{Tenant: "lab", Project: "compute"}
	manifest := marshalReleasePreflightFixture(t, cloudPreflightManifest{Version: 3, Tenant: scope.Tenant, Project: scope.Project, Cases: []cloudPreflightCase{entry}})
	var collected bytes.Buffer
	err := RunProjectCloudPreflight(ctx, identity.NewAccountAdmin(db), scope, siteToken,
		preflightControllerProfiles(t, map[string]string{entry.CredentialRef: profilePath}), bytes.NewReader(manifest), &collected, nil)
	var preflight cloudPreflightReport
	if err != nil || json.Unmarshal(collected.Bytes(), &preflight) != nil || !preflight.Passed || preflight.Cases[0].ProfileRevision != 2 {
		t.Fatalf("Redfish collection failed: %v, %s", err, &collected)
	}

	f := newReleaseGateFixture(t)
	f.policy.From, f.policy.Until = preflight.StartedAt.Add(-5*time.Minute), preflight.FinishedAt
	f.policy.RequireAPIRevision = true
	f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
	preflight.BuildRevision = f.policy.Revision
	archive := writeInventoryPreflightArchive(t, &f, manifest, preflight)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query, token string
		status       int
	}{
		{"account=rack", "", http.StatusUnauthorized},
		{"account=rack&account=rack", siteToken, http.StatusBadRequest},
		{"account=rack&unrecognized=yes", siteToken, http.StatusBadRequest},
		{"account=rack&account=unknown", siteToken, http.StatusForbidden},
	} {
		request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/tenants/lab/projects/compute/"+accounts.PreflightBindingsPath+"?"+tc.query, nil)
		if tc.token != "" {
			request.Header.Set("Authorization", "Bearer "+tc.token)
		}
		res := httptest.NewRecorder()
		api.ServeHTTP(res, request)
		if res.Code != tc.status || strings.Contains(res.Body.String(), "binding_fingerprint") || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected binding response for %q: %d %s", tc.query, res.Code, res.Body)
		}
	}
	f.additionalRead = func(r *http.Request) any {
		if r.URL.Path != "/prefix/v1/tenants/lab/projects/compute/"+accounts.PreflightBindingsPath {
			return nil
		}
		if r.URL.RawQuery != "account=rack" {
			t.Errorf("unexpected inventory account query: %s", r.URL.RawQuery)
		}
		request := r.Clone(r.Context())
		request.URL.Path = strings.TrimPrefix(request.URL.Path, "/prefix")
		request.Header.Set("Authorization", "Bearer "+siteToken)
		res := httptest.NewRecorder()
		api.ServeHTTP(res, request)
		if res.Header().Get("Cache-Control") != "no-store" || strings.Contains(res.Body.String(), entry.ExpectedIdentity) ||
			strings.Contains(res.Body.String(), entry.CredentialRef) {
			t.Error("binding response exposed private information or allowed caching")
		}
		var envelope struct {
			Data identity.ProjectAccountBindingEvidence
		}
		if res.Code == http.StatusOK && json.Unmarshal(res.Body.Bytes(), &envelope) != nil {
			t.Error("invalid project binding response")
		}
		return inventoryPreflightResponse{res.Code, envelope.Data}
	}
	wire := func(_ *http.Request, v any) (int, any) {
		if res, ok := v.(inventoryPreflightResponse); ok {
			return res.status, res.data
		}
		return http.StatusOK, v
	}
	server := serveReleaseFixture(t, f, wire)
	verify := func(t *testing.T, issue string) {
		t.Helper()
		result, err := f.run(t, server, nil, nil)
		if (err == nil) != (issue == "") || result.Passed != (issue == "") ||
			len(result.CloudPreflight) != 1 || result.CloudPreflight[0].Issue != issue {
			t.Fatalf("unexpected signed release verification: %+v, %v", result, err)
		}
	}
	verify(t, "")
	verifyBindingChange := func(t *testing.T, change, issue string) {
		t.Helper()
		var reads atomic.Int32
		changingServer := serveReleaseFixture(t, f, func(r *http.Request, v any) (int, any) {
			status, data := wire(r, v)
			if _, ok := v.(inventoryPreflightResponse); ok && reads.Add(1) == 1 && status == http.StatusOK {
				if _, err := db.ExecContext(r.Context(), change); err != nil {
					t.Errorf("更新主库账号状态失败: %v", err)
					return http.StatusInternalServerError, nil
				}
			}
			return status, data
		})
		result, err := f.run(t, changingServer, nil, nil)
		if err == nil || result.Passed || reads.Load() != 2 || len(result.CloudPreflight) != 1 ||
			!result.CloudPreflight[0].Passed || result.PreflightBindingSnapshotIssue != issue {
			t.Fatalf("发布未拒绝过期的主库账号绑定: %+v，读取 %d 次，错误 %v", result, reads.Load(), err)
		}
	}
	t.Run("stale Redfish profile recorded in archive", func(t *testing.T) {
		preflight.Cases[0].ProfileRevision = 1
		writeInventoryPreflightArchive(t, &f, manifest, preflight)
		verify(t, "cloud_preflight_profile_revisions_unverified")
		preflight.Cases[0].ProfileRevision = 2
		writeInventoryPreflightArchive(t, &f, manifest, preflight)
	})
	if f.cloudPreflight[0].Report.SHA256 != archive.Report.SHA256 {
		t.Fatal("approved archive was not restored")
	}
	t.Run("撤销项目查看授权", func(t *testing.T) {
		exec(`DELETE FROM cmp_cloud_account_grants WHERE (tenant_id,account_id,project_id)=('lab','rack','compute')`)
		verify(t, "cloud_preflight_account_bindings_unverified")
		exec(`INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('lab','rack','compute')`)
	})
	t.Run("核验期间撤销共享授权", func(t *testing.T) {
		verifyBindingChange(t, `DELETE FROM cmp_cloud_account_grants WHERE (tenant_id,account_id,project_id)=('lab','rack','compute')`,
			"cloud_preflight_binding_snapshot_unverified")
	})
	exec(`INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('lab','rack','compute') ON CONFLICT DO NOTHING`)
	t.Run("核验期间轮换凭据", func(t *testing.T) {
		verifyBindingChange(t, `UPDATE cmp_cloud_accounts SET credential_revision=3 WHERE (tenant_id,account_id)=('lab','rack')`,
			"cloud_preflight_binding_snapshot_changed")
	})
	t.Run("凭据绑定变化", func(t *testing.T) {
		preflight.Cases[0].ProfileRevision = 3
		preflight.Binding.Revisions[entry.Account] = 3
		writeInventoryPreflightArchive(t, &f, manifest, preflight)
		verify(t, "")
		exec(`UPDATE cmp_cloud_accounts SET credential_ref='new-private-ref' WHERE tenant_id='lab' AND account_id='rack'`)
		verify(t, "cloud_preflight_account_bindings_unverified")
		exec(`UPDATE cmp_cloud_accounts SET credential_ref=$1 WHERE tenant_id='lab' AND account_id='rack'`, entry.CredentialRef)
	})
	checkChassisEvidence := func(t *testing.T, mode string, temperature bool) {
		bmc, chassisEntry, source := newSitePreflightFixture(t, provider.Redfish, mode)
		chassisEntry.Account = entry.Account
		chassisEntry.MaxRequests = 11
		coverage := func(result *cloudPreflightResult) **redfishChassisPreflightResult { return &result.RedfishChassis }
		if temperature {
			chassisEntry.RedfishTemperature = fixtureRedfishTemperatureSpec()
			coverage = func(result *cloudPreflightResult) **redfishChassisPreflightResult { return &result.RedfishTemperature }
		} else {
			chassisEntry.RedfishChassis = fixtureRedfishChassisSpec()
		}
		var chassisProfile cloud.RedfishProfile
		if err := cloud.LoadPrivateProfile(source, &chassisProfile); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRowContext(t.Context(), `SELECT credential_revision FROM cmp_cloud_accounts
			WHERE tenant_id='lab' AND account_id='rack'`).Scan(&chassisProfile.CredentialRevision); err != nil {
			t.Fatal(err)
		}
		path := writeReleaseFixture(t, t.TempDir(), "chassis.json", marshalReleasePreflightFixture(t, chassisProfile))
		getenv := preflightControllerProfiles(t, map[string]string{chassisEntry.CredentialRef: path})
		chassisManifest := marshalReleasePreflightFixture(t, cloudPreflightManifest{
			Version: 3, Tenant: scope.Tenant, Project: scope.Project, Cases: []cloudPreflightCase{chassisEntry},
		})
		collect := func(expectedIssue string) cloudPreflightReport {
			t.Helper()
			var output bytes.Buffer
			err := RunProjectCloudPreflight(t.Context(), identity.NewAccountAdmin(db), scope, siteToken,
				getenv, bytes.NewReader(chassisManifest), &output, nil)
			var report cloudPreflightReport
			passed := expectedIssue == ""
			if json.Unmarshal(output.Bytes(), &report) != nil || report.BindingIssue != expectedIssue ||
				report.Passed != passed || (err == nil) != passed {
				t.Fatalf("机箱预检的项目绑定结果不符，错误 %v，报告 %s", err, &output)
			}
			if strings.Contains(output.String(), fixturePowerSerial) || strings.Contains(output.String(), fixtureSessionToken) ||
				strings.Contains(output.String(), fixtureRack) || strings.Contains(output.String(), "private-node-one") ||
				strings.Contains(output.String(), "87.4") {
				t.Fatal("机箱报告泄露了组件标识、管理路径、主机名或会话凭据")
			}
			return report
		}
		if report := collect("account_binding_unverified"); len(report.Cases) != 0 || bmc.requests.Load() != 0 {
			t.Fatal("共享项目触发了归属项目的专用机箱预检")
		}
		exec(`UPDATE cmp_cloud_accounts SET project_id='compute' WHERE tenant_id='lab' AND account_id='rack'`)
		report := collect("")
		report.BuildRevision = f.policy.Revision
		f.policy.Until = report.FinishedAt
		server = serveReleaseFixture(t, f, wire)
		result := coverage(&report.Cases[0])
		evidence := *result
		if evidence == nil || evidence.SystemsWithCompleteCoverage != 1 || evidence.SystemsMeetingMinimums != 1 {
			t.Fatalf("应有一台服务器具备完整机箱证据，实际 %+v", evidence)
		}
		writeInventoryPreflightArchive(t, &f, chassisManifest, report)
		verify(t, "")

		for _, incorrect := range []*redfishChassisPreflightResult{nil, {}, {SystemsWithCompleteCoverage: 3, SystemsMeetingMinimums: 1}} {
			*result = incorrect
			writeInventoryPreflightArchive(t, &f, chassisManifest, report)
			verify(t, "cloud_preflight_cases_unverified")
		}
		*result = evidence
		writeInventoryPreflightArchive(t, &f, chassisManifest, report)

		reads := 0
		admin := identity.NewAccountAdmin(db)
		binding := cloudPreflightBindingSource{scope: scope, read: func(ctx context.Context, accounts []string) (identity.CloudAccountBindingSnapshot, error) {
			reads++
			if reads == 2 {
				exec(`UPDATE cmp_cloud_accounts SET project_id='facilities' WHERE tenant_id='lab' AND account_id='rack'`)
			}
			return admin.ReadCloudAccountBindings(ctx, siteToken, scope, accounts)
		}}
		var changed bytes.Buffer
		err := runCloudPreflight(t.Context(), getenv, bytes.NewReader(chassisManifest), &changed, nil, &binding)
		var invalidated cloudPreflightReport
		if err == nil || json.Unmarshal(changed.Bytes(), &invalidated) != nil || reads != 2 ||
			invalidated.BindingIssue != "account_binding_changed" || invalidated.Binding != nil || len(invalidated.Cases) != 0 {
			t.Fatalf("预检期间移交账号后，采证结果未撤销，错误 %v，报告 %s", err, &changed)
		}
		verify(t, "cloud_preflight_account_bindings_unverified")
	}
	t.Run("机箱证据绑定账号归属", func(t *testing.T) {
		checkChassisEvidence(t, "session chassis", false)
	})
	t.Run("温度证据绑定账号归属", func(t *testing.T) {
		checkChassisEvidence(t, "session chassis temperature", true)
	})
	t.Run("内存与处理器证据绑定账号归属和设备清单", func(t *testing.T) {
		checkSignedRedfishComponentPreflight(t, db, scope, siteToken, &f, wire)
	})
}

type inventoryPreflightResponse struct {
	status int
	data   identity.ProjectAccountBindingEvidence
}

func writeInventoryPreflightArchive(t *testing.T, f *releaseGateFixture, manifest []byte, report cloudPreflightReport) releaseCloudPreflightArchive {
	t.Helper()
	raw := marshalReleasePreflightFixture(t, report)
	batch := releaseCloudPreflightArchive{Name: "site-inventory",
		Manifest: releaseArtifact{Path: "manifest-site.json", SHA256: releaseSHA256(manifest)},
		Report:   releaseArtifact{Path: "report-site.json", SHA256: releaseSHA256(raw)}}
	writeReleaseFixture(t, f.root, batch.Manifest.Path, manifest)
	writeReleaseFixture(t, f.root, batch.Report.Path, raw)
	f.cloudPreflight = []releaseCloudPreflightArchive{batch}
	f.policy.CloudPreflight = []releaseCloudPreflightPolicy{{Name: batch.Name, ManifestSHA256: batch.Manifest.SHA256}}
	return batch
}
