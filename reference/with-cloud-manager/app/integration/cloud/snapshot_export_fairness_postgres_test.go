package cloudtest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
)

const quietExportToken = "fixture-quiet-tenant-project-reader"
const normalExportRoot = "/v1/tenants/tenant/projects/home"
const alternateExportRoot = "/v1/tenants/tenant/projects/other"
const quietExportRoot = "/v1/tenants/foreign/projects/home"
const largeCSVExport = "/assets/export-large"
const cmdbSnapshotExport = "/governance/cmdb-snapshot"

func TestAcceptanceSnapshotExportIsolationAcrossReplicas(t *testing.T) {
	db := seedLargeAssetExport(t, 3)
	seedQuietExportTenant(t, db)
	first, second := snapshotExportReplica(t, db), snapshotExportReplica(t, db)
	store := inventory.NewStore(db)
	project := identity.Scope{Tenant: "tenant", Project: "home"}
	for _, held := range []string{"CSV", "CMDB"} {
		t.Run(held, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			active, done := make(chan struct{}), make(chan error, 1)
			hold := func() error {
				close(active)
				<-ctx.Done()
				return ctx.Err()
			}
			go func() {
				if held == "CSV" {
					q := inventory.Query{Tenant: project.Tenant, Project: project.Project, Limit: 50}
					_, err := store.BuildAssetExport(ctx, largeAssetToken, q, nil, func([]inventory.Asset) error { return hold() })
					done <- err
					return
				}
				done <- store.StreamCMDB(ctx, largeAssetToken, project, func(time.Time) error { return nil }, func(inventory.CMDBAsset) error { return hold() })
			}()
			select {
			case <-active:
			case err := <-done:
				t.Fatalf("snapshot never reached the hold point: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("snapshot did not reach the hold point")
			}
			for _, path := range []string{largeCSVExport, cmdbSnapshotExport} {
				checkSnapshotExportResponse(t, second, http.MethodGet, alternateExportRoot+path, largeAssetToken, http.StatusTooManyRequests)
				checkSnapshotExportResponse(t, first, http.MethodGet, normalExportRoot+path, largeAssetToken, http.StatusTooManyRequests)
				checkSnapshotExportResponse(t, second, http.MethodHead, normalExportRoot+path, largeAssetToken, http.StatusOK)
				checkSnapshotExportResponse(t, second, http.MethodGet, normalExportRoot+path, "fixture-invalid-snapshot-export", http.StatusUnauthorized)
				checkSnapshotExportResponse(t, second, http.MethodGet, quietExportRoot+path, quietExportToken, http.StatusOK)
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("blocked staging did not cancel: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the snapshot did not release its transaction on cancellation")
			}
			checkSnapshotExportResponse(t, second, http.MethodGet, normalExportRoot+largeCSVExport, largeAssetToken, http.StatusOK)
			checkSnapshotExportResponse(t, first, http.MethodGet, normalExportRoot+cmdbSnapshotExport, largeAssetToken, http.StatusOK)
		})
	}
}

func TestAcceptanceSlowSnapshotDownloadLeavesReplicaSlotForAnotherTenant(t *testing.T) {
	db := seedLargeAssetExport(t, 3)
	seedQuietExportTenant(t, db)
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	first := httptest.NewTLSServer(app)
	t.Cleanup(first.Close)
	second := snapshotExportReplica(t, db)
	for _, path := range []string{largeCSVExport, cmdbSnapshotExport} {
		t.Run(path, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			request := httptest.NewRequestWithContext(ctx, http.MethodGet, normalExportRoot+path, nil)
			request.Header.Set("Authorization", "Bearer "+largeAssetToken)
			target := &slowSnapshotResponse{ResponseRecorder: httptest.NewRecorder(), ctx: ctx, active: make(chan struct{})}
			done := make(chan struct{})
			go func() {
				defer close(done)
				app.ServeHTTP(target, request)
			}()
			select {
			case <-target.active:
			case <-done:
				t.Fatal("snapshot did not reach the download hold point")
			case <-time.After(5 * time.Second):
				t.Fatal("snapshot did not begin downloading")
			}
			checkSnapshotExportResponse(t, first, http.MethodGet, alternateExportRoot+path, largeAssetToken, http.StatusTooManyRequests)
			checkSnapshotExportResponse(t, first, http.MethodGet, quietExportRoot+path, quietExportToken, http.StatusOK)
			checkSnapshotExportResponse(t, second, http.MethodGet, normalExportRoot+path, largeAssetToken, http.StatusOK)
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("slow download did not release its replica slot")
			}
			checkSnapshotExportResponse(t, first, http.MethodGet, normalExportRoot+path, largeAssetToken, http.StatusOK)
		})
	}
}

type slowSnapshotResponse struct {
	*httptest.ResponseRecorder
	ctx    context.Context
	active chan struct{}
}

func (w *slowSnapshotResponse) Write(_ []byte) (int, error) {
	close(w.active)
	<-w.ctx.Done()
	return 0, w.ctx.Err()
}

func snapshotExportReplica(t *testing.T, db *sql.DB) *httptest.Server {
	t.Helper()
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	return server
}

func checkSnapshotExportResponse(t *testing.T, server *httptest.Server, method, path, token string, status int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	data, readErr := io.ReadAll(response.Body)
	if err := errors.Join(readErr, response.Body.Close()); err != nil || response.StatusCode != status {
		t.Fatalf("%s %s status=%d want=%d err=%v body=%s", method, path, response.StatusCode, status, err, data)
	}
	if status == http.StatusTooManyRequests && (response.Header.Get("Retry-After") != "2" || response.Header.Get("Content-Disposition") != "" ||
		response.Header.Get(models.AssetExportAdmission) != models.AssetExportBusy) {
		t.Fatal("snapshot contention returned invalid retry headers")
	}
}

func seedQuietExportTenant(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
		VALUES ('foreign','reader','service','local','reader');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role)
		VALUES ('foreign','home','reader','viewer'),('tenant','other','reader','viewer');`); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(quietExportToken))
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'foreign','reader',now()+interval '10 minutes')`, hash[:]); err != nil {
		t.Fatal(err)
	}
}
