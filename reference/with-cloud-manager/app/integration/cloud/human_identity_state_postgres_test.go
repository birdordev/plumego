package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	consolehttp "with-cloud-manager/app/handlers/console"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/audit"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceHumanIdentityLifecycle(t *testing.T) {
	db, handler := prepareFreshnessReport(t)
	ctx := t.Context()
	const issuer = "https://issuer.example.test"
	const compute = "/v1/tenants/lab/projects/compute"
	const shared = "/v1/tenants/lab/projects/shared"
	const foreign = "/v1/tenants/foreign/projects/compute"
	execFreshness(t, db, `UPDATE cmp_memberships SET role='admin' WHERE tenant_id='lab' AND project_id='compute' AND principal_id IN ('viewer','browser');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
		VALUES ('foreign','browser','human','https://issuer.example.test','other-realm-subject');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role)
		VALUES ('lab','shared','browser','admin'),('foreign','compute','browser','admin');
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
		VALUES ('lab','scoped-openstack','compute','openstack','fixture/openstack','nova:scoped','write_enabled');
		INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('lab','scoped-openstack','test-region','instance',1,now());
		INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,'7cc45b50-9ae6-4baa-8c9d-f9c1a600278d','identity-state-worker','stopped',1 FROM cmp_inventory_scopes
		WHERE account_id='scoped-openstack';`)

	sessions := identity.NewBrowserSessions(db)
	login := func(tenant, subject string) string {
		t.Helper()
		credential, err := sessions.Login(ctx, tenant, issuer, subject, "")
		if err != nil {
			t.Fatal(err)
		}
		return credential
	}
	original := login("lab", "freshness")
	another := login("lab", "freshness")
	isolated := login("foreign", "other-realm-subject")
	call := func(method, path, body, credential string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: consolehttp.ConsoleCookie, Value: credential})
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "https://freshness.example.test")
			req.Header.Set(consolehttp.ConsoleCSRFHeader, consolehttp.ConsoleCSRF(credential))
			req.Header.Set("Idempotency-Key", "before-human-state-change")
			req.Header.Set("If-Match", `"1"`)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		requireFreshnessStatus(t, response, want)
		return response
	}
	installer := identity.NewIdentityInstaller(db)
	run := func(args ...string) (string, error) {
		var output bytes.Buffer
		err := commands.RunIdentityInstall(ctx, installer, args, nil, &output)
		return output.String(), err
	}
	checkState := func(state bool, revision int64, args ...string) {
		t.Helper()
		out, err := run(args...)
		var value identity.HumanIdentityState
		if err != nil || json.Unmarshal([]byte(out), &value) != nil || value.Active != state || value.Revision != revision ||
			value.Principal != "browser" || value.Tenant != "lab" || strings.Contains(out, issuer) {
			t.Fatalf("invalid identity state response: %v %+v", err, value)
		}
	}
	reject := func(expected error, args ...string) {
		t.Helper()
		out, err := run(args...)
		if out != "" || !errors.Is(err, expected) {
			t.Fatalf("identity command returned output or error %v, want %v", err, expected)
		}
	}
	checkState(true, 1, "human-get", "lab", "browser")
	reject(identity.ErrHumanIdentityMissing, "human-get", "lab", "viewer")
	reject(identity.ErrLastProjectAdmin, "human-set", "lab", "browser", "1", "disable")
	call("GET", shared+"/assets", "", original, 200)
	execFreshness(t, db, `UPDATE cmp_memberships SET role='admin'
		WHERE (tenant_id,project_id,principal_id)=('lab','shared','viewer');
		UPDATE cmp_service_tokens SET revoked_at=now() WHERE (tenant_id,principal_id)=('lab','viewer')`)
	reject(identity.ErrLastProjectAdmin, "human-set", "lab", "browser", "1", "disable")
	execFreshness(t, db, "UPDATE cmp_service_tokens SET revoked_at=NULL WHERE (tenant_id,principal_id)=('lab','viewer')")

	var accepted operations.Operation
	testsupport.DecodeProjectData(t, call("POST", compute+"/instance-operations",
		`{"account":"scoped-openstack","region":"test-region","asset_id":"7cc45b50-9ae6-4baa-8c9d-f9c1a600278d","action":"start"}`,
		original, 202), &accepted)
	if accepted.Status != "queued" {
		t.Fatalf("operation did not enter the write queue: %+v", accepted)
	}

	execFreshness(t, db, `ALTER TABLE cmp_project_audit ADD CONSTRAINT reject_test_human_state
		CHECK (action<>'set-human-state') NOT VALID`)
	out, err := run("human-set", "lab", "browser", "1", "disable")
	if out != "" || err == nil || strings.Contains(err.Error(), "reject_test_human_state") {
		t.Fatalf("audit failure escaped or succeeded: %v", err)
	}
	call("GET", compute+"/assets", "", original, 200)
	call("GET", shared+"/assets", "", another, 200)
	checkState(true, 1, "human-get", "lab", "browser")
	execFreshness(t, db, "ALTER TABLE cmp_project_audit DROP CONSTRAINT reject_test_human_state")

	checkState(false, 2, "human-set", "lab", "browser", "1", "disable")
	checkState(false, 2, "human-set", "lab", "browser", "2", "disable")
	reject(identity.ErrHumanIdentityStale, "human-set", "lab", "browser", "1", "enable")
	call("GET", compute+"/assets", "", original, 401)
	call("GET", shared+"/assets", "", another, 401)
	call("GET", foreign+"/assets", "", isolated, 200)
	if _, err := sessions.Login(ctx, "lab", issuer, "freshness", ""); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("disabled human signed in: %v", err)
	}
	checkState(true, 3, "human-set", "lab", "browser", "2", "enable")
	call("GET", compute+"/assets", "", original, 401)
	call("GET", shared+"/assets", "", another, 401)
	current := login("lab", "freshness")
	call("GET", compute+"/assets", "", current, 200)
	call("GET", shared+"/assets", "", current, 200)
	verifyOperationFencedAfterReenable(t, db, accepted.ID)

	for _, project := range []string{compute, shared} {
		response := scheduleResponse(t, handler, "GET", project+"/audit?category=project_access", freshnessToken, "", "", 200)
		var history audit.Page
		testsupport.DecodeProjectData(t, response, &history)
		if len(history.Items) != 2 || history.Items[0].Outcome != "enabled" || history.Items[1].Outcome != "disabled" ||
			history.Items[0].Action != "set-human-state" || history.Items[0].Revision != 3 {
			t.Fatalf("invalid state audit for %s: %+v", project, history)
		}
	}
	historyText, err := run("history", "lab")
	var history identity.IdentityInstallHistory
	if err != nil || json.Unmarshal([]byte(historyText), &history) != nil || len(history.Items) != 2 ||
		history.Items[0].Active == nil || *history.Items[0].Active || history.Items[1].StateRevision != 3 {
		t.Fatalf("invalid identity installation history: %v %+v", err, history)
	}
	start := make(chan struct{})
	membershipStatus := make(chan int, 1)
	identityErr := make(chan error, 1)
	go func() {
		<-start
		req := httptest.NewRequestWithContext(ctx, "PUT", compute+"/members/viewer", strings.NewReader(`{"role":"admin","active":false}`))
		req.AddCookie(&http.Cookie{Name: consolehttp.ConsoleCookie, Value: current})
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://freshness.example.test")
		req.Header.Set(consolehttp.ConsoleCSRFHeader, consolehttp.ConsoleCSRF(current))
		req.Header.Set("If-Match", `"2"`)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		membershipStatus <- res.Code
	}()
	go func() {
		<-start
		_, err := run("human-set", "lab", "browser", "3", "disable")
		identityErr <- err
	}()
	close(start)
	status, installErr := <-membershipStatus, <-identityErr
	projectUpdated := status == http.StatusOK && errors.Is(installErr, identity.ErrLastProjectAdmin)
	identityUpdated := status == http.StatusUnauthorized && installErr == nil
	if !projectUpdated && !identityUpdated {
		t.Fatalf("competing project/tenant changes: membership=%d installer=%v", status, installErr)
	}
}

func verifyOperationFencedAfterReenable(t *testing.T, db *sql.DB, operationID string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	var connects atomic.Int32
	done := make(chan error, 1)
	go func() {
		done <- operations.NewStore(db).RunWorker(ctx, func(context.Context, identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			connects.Add(1)
			return nil, errors.New("provider must not be contacted")
		})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("worker returned %v", err)
		}
	}()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		var status, reason string
		err := db.QueryRowContext(ctx, `SELECT status,COALESCE(outcome_reason,'') FROM cmp_instance_operations WHERE operation_id=$1`, operationID).
			Scan(&status, &reason)
		if err != nil {
			t.Fatal(err)
		}
		if status == "failed" {
			if reason != "dispatch_unavailable" || connects.Load() != 0 {
				t.Fatalf("authorization fence failed: reason=%s connects=%d", reason, connects.Load())
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("worker did not reject old authorization: last status=%s reason=%s", status, reason)
		case <-ticker.C:
		}
	}
}
