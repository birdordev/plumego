package cloudtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	billingservice "with-cloud-manager/app/services/billing"
	"with-cloud-manager/internal/billing"
)

func TestAcceptanceProjectBillingClose(t *testing.T) {
	db, api := setupBillingSummary(t)
	seedBillingSummary(t, db)
	store := billing.NewStore(db)
	manifest := billing.ProjectCloseManifest{Version: 1, Tenant: "tenant", Project: "finance", Period: "2026-11", Source: billing.Native}
	for _, account := range []string{"ali", "hw", "tc"} {
		key := billing.Key{Tenant: manifest.Tenant, Project: manifest.Project, Period: manifest.Period, Source: manifest.Source, Account: account}
		report, err := store.Get(t.Context(), summaryAdmin, key, 0)
		if err != nil {
			t.Fatal(err)
		}
		manifest.Accounts = append(manifest.Accounts, projectCloseApproval(report))
	}

	result := runProjectClose(t, db, manifest, "blank", "account_not_approved")
	if result.EligibleAccounts != 4 {
		t.Fatalf("wrong project scope: %+v", result.Accounts)
	}
	blank := manifest.Accounts[2]
	blank.Account = "blank"
	manifest.Accounts = append(manifest.Accounts, blank)
	runProjectClose(t, db, manifest, "blank", "current_report_missing")

	key := billing.Key{Tenant: "tenant", Project: "finance", Account: "blank", Period: "2026-11", Source: billing.Native}
	profile := billing.Manifest{Provider: "tencent-cvm", Columns: &billing.Columns{Account: "Account", Period: "Month", Billed: "Billed"},
		Currency: "CNY", ExpectedBilled: map[string]string{"CNY": "0"}}
	empty, err := store.Import(t.Context(), key, profile, 0, [][]byte{[]byte("Account,Month,Billed\n")})
	if err != nil {
		t.Fatal(err)
	}
	manifest.Accounts[3] = projectCloseApproval(empty)
	result = runProjectClose(t, db, manifest, "", "")
	if len(result.Accounts) != 4 || result.Accounts[1].Report == nil || result.Accounts[1].Report.Rows != 0 ||
		result.Accounts[3].CurrentReport.Revision != "9007199254740993" {
		t.Fatalf("zero invoice or exact version was lost: %+v", result.Accounts)
	}
	checkProjectCloseHTTP(t, db, api, manifest)

	wrong := manifest
	wrong.Accounts = slices.Clone(manifest.Accounts)
	wrong.Accounts[3].Account = "suspended"
	runProjectClose(t, db, wrong, "suspended", "account_not_eligible")
	wrong = manifest
	wrong.Source = billing.Focus
	runProjectClose(t, db, wrong, "tc", "current_report_missing")
	wrong = manifest
	wrong.Project = "shared"
	report := runProjectClose(t, db, wrong, "tc", "account_not_eligible")
	if report.EligibleAccounts != 0 {
		t.Fatalf("shared account disclosed billing scope: %+v", report.Accounts)
	}

	checkProjectCloseSnapshot(t, db, store, manifest)
	runProjectClose(t, db, manifest, "ali", "current_revision_mismatch")
}

func projectCloseApproval(report billing.Report) billing.ProjectCloseAccount {
	approval := billing.ProjectCloseAccount{Account: report.Account, Provider: report.Provider,
		Revision: report.Revision, ReportSHA256: report.Digest}
	for _, total := range report.Totals {
		approval.Totals = append(approval.Totals, billing.CloseControl{Currency: total.Currency, Billed: total.Billed, Effective: total.Effective})
	}
	return approval
}

func runProjectClose(t *testing.T, db *sql.DB, manifest billing.ProjectCloseManifest, account, issue string) billing.ProjectCloseReport {
	t.Helper()
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "approved.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"billing-verify-project-close", path}
	if !cloudmanager.ValidCommand(args) {
		t.Fatal("project close command is not registered")
	}
	var output bytes.Buffer
	err = billingservice.RunBillingStorageCommand(t.Context(), db, args, &output)
	var report struct {
		billing.ProjectCloseReport
		ManifestSHA256 string `json:"manifest_sha256"`
	}
	if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil || (err == nil) != (issue == "") ||
		report.Passed != (issue == "") || report.AsOf.IsZero() || report.ManifestSHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) ||
		strings.Contains(output.String(), "billing-private-label") || strings.Contains(output.String(), "outside-tc-id") ||
		(issue != "" && !slices.ContainsFunc(report.Accounts, func(row billing.ProjectCloseAccountResult) bool {
			return row.Account == account && row.Issue == issue
		})) {
		t.Fatalf("project close output=%s run=%v decode=%v", &output, err, decodeErr)
	}
	return report.ProjectCloseReport
}

func checkProjectCloseSnapshot(t *testing.T, db *sql.DB, store billing.Store, manifest billing.ProjectCloseManifest) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	blocker, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Rollback() }()
	if _, err := blocker.ExecContext(ctx, "LOCK TABLE cmp_billing_parts IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		report billing.ProjectCloseReport
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		report, err := store.VerifyProjectClose(ctx, manifest)
		done <- outcome{report: report, err: err}
	}()
	pitrWait(t, "project close to reach archive reads", func(ctx context.Context) (bool, error) {
		var waiting bool
		err := db.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_locks WHERE relation='cmp_billing_parts'::regclass AND NOT granted)`).Scan(&waiting)
		return waiting, err
	})
	if _, err := blocker.ExecContext(ctx, `UPDATE cmp_billing_reports SET revision=2
		WHERE (tenant_id,project_id,account_id,source,period)=('tenant','finance','ali','native','2026-11-01')`); err != nil {
		t.Fatal(err)
	}
	if err := blocker.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if got.err != nil || !got.report.Passed || got.report.Accounts[0].CurrentReport.Revision != "1" {
			t.Fatalf("one close run mixed database snapshots: %+v %v", got.report, got.err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
