package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func verifyClassicCacheRecoverySources(t *testing.T, db *sql.DB, local *httptest.Server, store operations.Store, scope identity.Scope,
	input operations.CacheRecoveryInput, older, newer operations.Operation) {
	t.Helper()
	ctx := t.Context()
	path := cacheRenameBase + "project/assets/caches/" + input.SourceID + "/recovery-sources"
	query := url.Values{"account": {input.Account}, "region": {input.Region}, "limit": {"1"}}
	read := func() (operations.CacheRecoverySources, string) {
		t.Helper()
		res := scheduleResponse(t, local.Config.Handler, http.MethodGet, path+"?"+query.Encode(), cacheRenameActor, "", "", http.StatusOK)
		if res.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("recovery sources are cacheable")
		}
		var envelope struct {
			Data operations.CacheRecoverySources
		}
		if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Data, res.Body.String()
	}
	first, body := read()
	if len(first.Items) != 1 || first.Items[0].OperationID != newer.ID || first.Items[0].FileCount != 2 || first.Next == "" ||
		!first.Items[0].NotAfter.After(time.Now()) {
		t.Fatalf("unexpected first recovery source page: %+v", first)
	}
	var recorded time.Time
	if err := db.QueryRowContext(ctx, `SELECT backup_evidence_valid_until FROM cmp_cache_backup_intents WHERE operation_id=$1`, newer.ID).Scan(&recorded); err != nil ||
		!first.Items[0].NotAfter.Equal(recorded) {
		t.Fatalf("candidate deadline differs from recorded file expiry: %v", err)
	}
	for _, private := range []string{alibabaBackupJobA, alibabaBackupJobB, alibabaBackupDownloadURL} {
		if strings.Contains(body, private) {
			t.Fatal("candidate response exposed private proof")
		}
	}
	query.Set("cursor", first.Next)
	second, _ := read()
	if len(second.Items) != 1 || second.Items[0].OperationID != older.ID || second.Next != "" {
		t.Fatalf("unexpected second recovery source page: %+v", second)
	}
	var output bytes.Buffer
	args := []string{"cache-recovery-sources", scope.Tenant, scope.Project, input.SourceID,
		"--account", input.Account, "--region", input.Region, "--cursor", first.Next, "--limit", "1"}
	if err := commands.RunAssetsClient(ctx, args, local.URL, cacheRenameActor, &output, local.Client().Transport); err != nil || !strings.Contains(output.String(), older.ID) {
		t.Fatalf("CLI did not read the second page: %v", err)
	}
	scheduleResponse(t, local.Config.Handler, http.MethodGet, path+"?"+query.Encode(), "", "", "", http.StatusUnauthorized)
	scheduleResponse(t, local.Config.Handler, http.MethodGet, strings.Replace(path, "/project/", "/other/", 1)+"?"+query.Encode(),
		cacheRenameActor, "", "", http.StatusForbidden)
	if _, err := db.ExecContext(ctx, `UPDATE cmp_memberships SET role='viewer' WHERE tenant_id='tenant' AND principal_id='operator'`); err != nil {
		t.Fatal(err)
	}
	scheduleResponse(t, local.Config.Handler, http.MethodGet, path+"?"+query.Encode(), cacheRenameActor, "", "", http.StatusForbidden)
	if _, err := db.ExecContext(ctx, `UPDATE cmp_memberships SET role='admin' WHERE tenant_id='tenant' AND principal_id='operator'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE cmp_cache_backup_intents SET backup_evidence_valid_until=statement_timestamp()-interval '1 second' WHERE operation_id=$1`, older.ID); err != nil {
		t.Fatal(err)
	}
	second, _ = read()
	if len(second.Items) != 0 {
		t.Fatal("expired backup was returned as a candidate")
	}
	if _, err := store.SubmitCacheRecovery(ctx, cacheRenameActor, scope, "expired-ledger-backup", 1, input); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("expired backup was accepted: %v", err)
	}
	query.Del("cursor")
	if _, err := db.ExecContext(ctx, `UPDATE cmp_inventory_scopes SET credential_revision=2 WHERE account_id=$1`, input.Account); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE cmp_cloud_accounts SET credential_revision=2 WHERE account_id=$1`, input.Account); err != nil {
		t.Fatal(err)
	}
	if page, _ := read(); len(page.Items) != 0 {
		t.Fatal("backup evidence from the previous credential revision was returned")
	}
	scheduleResponse(t, local.Config.Handler, http.MethodGet, path+"?"+query.Encode()+"&cursor="+url.QueryEscape(first.Next), cacheRenameActor, "", "", http.StatusBadRequest)
}
