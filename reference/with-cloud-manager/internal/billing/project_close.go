package billing

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"
)

const maxProjectCloseAccounts = 64

var ErrProjectCloseAccountLimit = errors.New("project billing close supports at most 64 eligible accounts")
var ErrProjectCloseReplayLimit = errors.New("project billing close exceeds the online replay budget")

type ProjectCloseManifest struct {
	Version  int                   `json:"version"`
	Tenant   string                `json:"tenant"`
	Project  string                `json:"project"`
	Period   string                `json:"period"`
	Source   string                `json:"source"`
	Accounts []ProjectCloseAccount `json:"accounts"`

	AllocationTotals []ProjectCloseAllocationControl `json:"allocation_totals,omitempty"`
}

type ProjectCloseAccount struct {
	Account      string             `json:"account"`
	Provider     string             `json:"provider"`
	Revision     int64              `json:"revision,string"`
	ReportSHA256 string             `json:"report_sha256"`
	PullEvidence *ClosePullEvidence `json:"pull_evidence,omitempty"`
	Totals       []CloseControl     `json:"totals"`

	Allocation *ProjectCloseAllocationApproval `json:"allocation,omitempty"`
}

type ProjectCloseReport struct {
	AsOf             time.Time                   `json:"as_of"`
	Tenant           string                      `json:"tenant"`
	Project          string                      `json:"project"`
	Period           string                      `json:"period"`
	Source           string                      `json:"source"`
	EligibleAccounts int                         `json:"eligible_accounts"`
	Accounts         []ProjectCloseAccountResult `json:"accounts"`
	Passed           bool                        `json:"passed"`

	Allocation *ProjectCloseAllocationResult `json:"allocation,omitempty"`
}

type ProjectCloseAccountResult struct {
	Account       string                  `json:"account"`
	CurrentReport *ProjectReportReference `json:"current_report,omitempty"`
	Issue         string                  `json:"issue,omitempty"`
	Report        *CloseReport            `json:"report,omitempty"`

	ApprovedAllocation *ProjectCloseAllocationApproval `json:"approved_allocation,omitempty"`
	CurrentAllocation  *ProjectCloseAllocationApproval `json:"current_allocation,omitempty"`
}

type projectClosePlan struct {
	billing    CloseManifest
	allocation *ProjectCloseAllocationApproval
}

func (m ProjectCloseManifest) approvedAccounts() (map[string]projectClosePlan, error) {
	if len(m.Accounts) > maxProjectCloseAccounts {
		return nil, ErrProjectCloseAccountLimit
	}
	if len(m.Accounts) == 0 || !m.validAllocationControls() {
		return nil, ErrInvalid
	}
	approved := make(map[string]projectClosePlan, len(m.Accounts))
	for _, account := range m.Accounts {
		plan := CloseManifest{Version: 1, Tenant: m.Tenant, Project: m.Project, Period: m.Period, Source: m.Source,
			Account: account.Account, Provider: account.Provider, Revision: account.Revision, ReportSHA256: account.ReportSHA256,
			PullEvidence: account.PullEvidence, Totals: account.Totals}
		if _, exists := approved[plan.Account]; exists || !plan.valid() || !account.Allocation.valid(m.Version) {
			return nil, ErrInvalid
		}
		approved[plan.Account] = projectClosePlan{billing: plan, allocation: account.Allocation}
	}
	return approved, nil
}

func (s Store) VerifyProjectClose(ctx context.Context, m ProjectCloseManifest) (ProjectCloseReport, error) {
	return s.verifyProjectClose(ctx, m, nil, nil)
}

func (s Store) VerifyProjectCloseAsAdmin(ctx context.Context, token string, m ProjectCloseManifest) (ProjectCloseReport, error) {
	budget := archiveReplayBudget{bytes: 16 << 20, rows: 50_000}
	return s.verifyProjectClose(ctx, m, &token, &budget)
}

func (s Store) verifyProjectClose(ctx context.Context, m ProjectCloseManifest, token *string,
	budget *archiveReplayBudget,
) (ProjectCloseReport, error) {
	approved, err := m.approvedAccounts()
	if err != nil {
		return ProjectCloseReport{}, err
	}
	result := ProjectCloseReport{Tenant: m.Tenant, Project: m.Project, Period: m.Period, Source: m.Source,
		Accounts: make([]ProjectCloseAccountResult, 0, len(approved)), Passed: true}
	err = dbutil.WithTransaction(ctx, s.db, readOnly(), func(tx *sql.Tx) error {
		if token != nil {
			if _, err := authorizeBilling(ctx, tx, *token, Key{Tenant: m.Tenant, Project: m.Project}); err != nil {
				return err
			}
		}
		var snapshot ProjectSummary
		// Reuse the account coverage of the cost summary. An empty currency only reads accounts and billing versions.
		q := ProjectSummaryQuery{Tenant: m.Tenant, Project: m.Project, From: m.Period, Through: m.Period,
			Source: m.Source, Limit: maxProjectCloseAccounts}
		if err := readProjectBillingSnapshot(ctx, tx, q, &snapshot); err != nil {
			return err
		}
		if len(snapshot.Accounts) > maxProjectCloseAccounts {
			return ErrProjectCloseAccountLimit
		}
		result.AsOf, result.EligibleAccounts = snapshot.AsOf.UTC(), len(snapshot.Accounts)
		var allocations []Allocation
		for _, account := range snapshot.Accounts {
			plan, exists := approved[account.Account]
			entry, allocation, err := verifyProjectCloseAccount(ctx, tx, account, plan, exists, budget)
			if err != nil {
				return err
			}
			result.Accounts = append(result.Accounts, entry)
			result.Passed = result.Passed && entry.Issue == "" && entry.Report != nil && entry.Report.Passed
			if allocation != nil {
				allocations = append(allocations, *allocation)
			}
			delete(approved, account.Account)
		}
		for _, account := range m.Accounts {
			if _, unknown := approved[account.Account]; unknown {
				result.Accounts = append(result.Accounts, ProjectCloseAccountResult{Account: account.Account, Issue: "account_not_eligible"})
				result.Passed = false
			}
		}
		if m.Version == 2 {
			allocation, err := verifyProjectAllocationTotals(m.AllocationTotals, allocations, len(snapshot.Accounts), len(m.Accounts))
			if err != nil {
				return err
			}
			result.Allocation = allocation
			result.Passed = result.Passed && allocation.Passed
		}
		return nil
	})
	if err != nil {
		return ProjectCloseReport{}, err
	}
	return result, nil
}

func verifyProjectCloseAccount(ctx context.Context, tx *sql.Tx, account ProjectReportAccount,
	approval projectClosePlan, approved bool, budget *archiveReplayBudget,
) (ProjectCloseAccountResult, *Allocation, error) {
	plan := approval.billing
	result := ProjectCloseAccountResult{Account: account.Account, CurrentReport: account.Report, ApprovedAllocation: approval.allocation}
	switch {
	case !approved:
		result.Issue = "account_not_approved"
	case account.Provider != plan.Provider:
		result.Issue = "provider_mismatch"
	case account.Report == nil:
		result.Issue = "current_report_missing"
	case account.Report.Revision != strconv.FormatInt(plan.Revision, 10):
		result.Issue = "current_revision_mismatch"
	case account.Report.Digest != plan.ReportSHA256:
		result.Issue = "report_digest_mismatch"
	default:
		archived, err := verifyArchivedReport(ctx, tx, plan.key(), plan.Revision, plan.PullEvidence, budget)
		if errors.Is(err, ErrCorrupt) {
			result.Issue = "archive_unverified"
		} else if err != nil {
			return ProjectCloseAccountResult{}, nil, err
		} else {
			report := compareApprovedClose(plan, archived.report)
			result.Report = &report
			if approval.allocation != nil {
				return verifyProjectCloseAllocation(ctx, tx, archived, result, *approval.allocation)
			}
		}
	}
	return result, nil, nil
}
