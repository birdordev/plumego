package cloudtest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/billing"
)

func TestAcceptanceProjectAllocationClose(t *testing.T) {
	db, api := setupBillingSummary(t)
	seedBillingSummary(t, db)
	store := billing.NewStore(db)
	manifest, keys := seedProjectAllocationClose(t, db, store)
	complete := runProjectClose(t, db, manifest, "", "")
	if complete.Allocation == nil || !complete.Allocation.Passed || complete.Allocation.VerifiedAccounts != 4 ||
		len(complete.Allocation.Totals) != 3 || complete.Allocation.Totals[0].Billed != "0.200000000001" ||
		complete.Allocation.Totals[0].Effective != nil || complete.Allocation.Totals[1].Billed != "2.000000000000" ||
		complete.Allocation.Totals[2].Billed != "0.000000000000" {
		t.Fatalf("unexpected multi-cloud allocation reconciliation: %+v", complete.Allocation)
	}
	for _, account := range complete.Accounts {
		if account.CurrentAllocation == nil || account.ApprovedAllocation == nil || *account.CurrentAllocation != *account.ApprovedAllocation {
			t.Fatalf("allocation provenance missing: %+v", account)
		}
	}

	badControls := manifest
	badControls.AllocationTotals = slices.Clone(manifest.AllocationTotals)
	one := "1"
	badControls.AllocationTotals[0].Billed, badControls.AllocationTotals[0].Effective = "0.2", &one
	badControls.AllocationTotals[1].Center = "unknown"
	difference := requestAllocationClose(t, api, badControls, summaryAdmin, http.StatusOK)
	if difference.Passed || difference.Allocation == nil || difference.Allocation.Passed ||
		len(difference.Allocation.Totals) != 4 || !slices.Equal(difference.Allocation.Totals[0].Issues,
		[]string{"billed_cost_mismatch", "effective_cost_unavailable"}) ||
		!slices.Equal(difference.Allocation.Totals[1].Issues, []string{"cost_center_missing"}) ||
		!slices.Equal(difference.Allocation.Totals[3].Issues, []string{"cost_center_unapproved"}) {
		t.Fatalf("incorrect per-center differences: %+v", difference)
	}
	if authorized := requestAllocationClose(t, api, manifest, summaryAdmin, http.StatusOK); !authorized.Passed || authorized.Allocation == nil || !authorized.Allocation.Passed {
		t.Fatalf("valid allocation approval did not pass through API: %+v", authorized)
	}
	requestAllocationClose(t, api, manifest, summaryViewer, http.StatusForbidden)

	legacy := manifest
	legacy.Version = 1
	requestAllocationClose(t, api, legacy, summaryAdmin, http.StatusBadRequest)
	duplicate := manifest
	duplicate.AllocationTotals = append(slices.Clone(manifest.AllocationTotals), manifest.AllocationTotals[0])
	if _, err := store.VerifyProjectClose(t.Context(), duplicate); !errors.Is(err, billing.ErrInvalid) {
		t.Fatalf("duplicate cost center and currency returned %v", err)
	}

	wrongPolicy := manifest
	wrongPolicy.Accounts = slices.Clone(manifest.Accounts)
	approval := *wrongPolicy.Accounts[0].Allocation
	approval.PolicySHA256 = strings.Repeat("0", 64)
	wrongPolicy.Accounts[0].Allocation = &approval
	rejected := runProjectClose(t, db, wrongPolicy, "ali", "allocation_policy_mismatch")
	if rejected.Allocation == nil || rejected.Allocation.Issue != "allocation_coverage_unverified" ||
		rejected.Allocation.VerifiedAccounts != 3 || len(rejected.Allocation.Totals) != 0 {
		t.Fatalf("partial allocations produced project totals: %+v", rejected.Allocation)
	}

	checkAllocationCloseSnapshot(t, db, store, manifest)
	runProjectClose(t, db, manifest, "ali", "allocation_revision_mismatch")
	ali := manifest.Accounts[0]
	updated, err := store.ReadAllocation(t.Context(), summaryAdmin, keys[ali.Account], ali.Revision, 0)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Accounts[0].Allocation = &billing.ProjectCloseAllocationApproval{Revision: updated.Revision, PolicySHA256: updated.PolicyDigest}
	execBillingSummary(t, db, `UPDATE cmp_billing_allocation_totals AS t SET billed=t.billed+1
		FROM cmp_billing_allocations AS a JOIN cmp_billing_reports AS r ON r.id=a.report_id
		WHERE t.allocation_id=a.allocation_id AND (r.tenant_id,r.account_id,r.source)=('tenant','ali','native')`)
	runProjectClose(t, db, manifest, "ali", "allocation_archive_unverified")

	key := keys["tc"]
	profile := billing.Manifest{Provider: "tencent-cvm", Columns: &billing.Columns{Account: "Account", Period: "Month", Billed: "Billed"}, Currency: "CNY"}
	revisedBill, err := store.Import(t.Context(), key, profile, manifest.Accounts[3].Revision, [][]byte{[]byte("Account,Month,Billed\n10001,2026-11,3\n")})
	if err != nil {
		t.Fatal(err)
	}
	allocationApproval := manifest.Accounts[3].Allocation
	manifest.Accounts[3] = projectCloseApproval(revisedBill)
	manifest.Accounts[3].Allocation = allocationApproval
	runProjectClose(t, db, manifest, "tc", "current_allocation_missing")
}

func seedProjectAllocationClose(t *testing.T, db *sql.DB, store billing.Store) (billing.ProjectCloseManifest, map[string]billing.Key) {
	t.Helper()
	manifest := billing.ProjectCloseManifest{Version: 2, Tenant: "tenant", Project: "finance", Period: "2026-11", Source: billing.Native}
	keys := make(map[string]billing.Key)
	accounts := []string{"ali", "blank", "hw", "tc"}
	for _, account := range accounts {
		keys[account] = billing.Key{Tenant: manifest.Tenant, Project: manifest.Project, Period: manifest.Period, Source: manifest.Source, Account: account}
	}
	profile := billing.Manifest{Provider: "tencent-cvm", Columns: &billing.Columns{Account: "Account", Period: "Month", Billed: "Billed"},
		Currency: "CNY", ExpectedBilled: map[string]string{"CNY": "0"}}
	if _, err := store.Import(t.Context(), keys["blank"], profile, 0, [][]byte{[]byte("Account,Month,Billed\n")}); err != nil {
		t.Fatal(err)
	}

	for _, account := range accounts {
		key := keys[account]
		report, err := store.Get(t.Context(), summaryAdmin, key, 0)
		if err != nil {
			t.Fatal(err)
		}
		policy := billing.AllocationPolicy{Default: []billing.AllocationShare{{Center: "platform", Weight: 10000}}}
		allocation, err := store.BuildAllocation(t.Context(), key, report.Revision, 0, policy)
		if err != nil {
			t.Fatal(err)
		}
		approval := projectCloseApproval(report)
		approval.Allocation = &billing.ProjectCloseAllocationApproval{Revision: allocation.Revision, PolicySHA256: allocation.PolicyDigest}
		manifest.Accounts = append(manifest.Accounts, approval)
	}
	execBillingSummary(t, db, `UPDATE cmp_billing_allocations AS a SET revision=9007199254740993
		FROM cmp_billing_reports AS r WHERE r.id=a.report_id AND (r.tenant_id,r.account_id,r.source,r.revision)=
		('tenant','tc','native',9007199254740993)`)
	manifest.Accounts[3].Allocation.Revision = 9007199254740993
	one := "1"
	manifest.AllocationTotals = []billing.ProjectCloseAllocationControl{
		{Center: "platform", CloseControl: billing.CloseControl{Currency: "CNY", Billed: "0.200000000001"}},
		{Center: "platform", CloseControl: billing.CloseControl{Currency: "USD", Billed: "2", Effective: &one}},
		{Center: "unallocated", CloseControl: billing.CloseControl{Currency: "CNY", Billed: "0"}},
	}
	return manifest, keys
}

func requestAllocationClose(t *testing.T, api http.Handler, manifest billing.ProjectCloseManifest, token string, status int) billing.ProjectCloseReport {
	t.Helper()
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	response := scheduleResponse(t, api, http.MethodPost, "/v1/tenants/tenant/projects/finance/billing/close-verification", token, "", string(raw), status)
	var result billing.ProjectCloseReport
	if status == http.StatusOK {
		testsupport.DecodeProjectData(t, response, &result)
	}
	return result
}

func checkAllocationCloseSnapshot(t *testing.T, db *sql.DB, store billing.Store, manifest billing.ProjectCloseManifest) {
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
	done := make(chan error, 1)
	go func() {
		result, err := store.VerifyProjectClose(ctx, manifest)
		if err == nil && (!result.Passed || result.Allocation == nil || !result.Allocation.Passed) {
			err = errors.New("close mixed allocation versions")
		}
		done <- err
	}()
	pitrWait(t, "allocation close archive replay", func(ctx context.Context) (bool, error) {
		var waiting bool
		err := db.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_locks WHERE relation='cmp_billing_parts'::regclass AND NOT granted)`).Scan(&waiting)
		return waiting, err
	})
	if _, err := blocker.ExecContext(ctx, `UPDATE cmp_billing_allocations AS a SET revision=2
		FROM cmp_billing_reports AS r WHERE a.report_id=r.id AND (r.tenant_id,r.account_id,r.source)=('tenant','ali','native')`); err != nil {
		t.Fatal(err)
	}
	if err := blocker.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
