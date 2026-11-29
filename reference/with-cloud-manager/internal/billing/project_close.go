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
}

type ProjectCloseAccount struct {
	Account      string             `json:"account"`
	Provider     string             `json:"provider"`
	Revision     int64              `json:"revision,string"`
	ReportSHA256 string             `json:"report_sha256"`
	PullEvidence *ClosePullEvidence `json:"pull_evidence,omitempty"`
	Totals       []CloseControl     `json:"totals"`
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
}

type ProjectCloseAccountResult struct {
	Account       string                  `json:"account"`
	CurrentReport *ProjectReportReference `json:"current_report,omitempty"`
	Issue         string                  `json:"issue,omitempty"`
	Report        *CloseReport            `json:"report,omitempty"`
}

func (m ProjectCloseManifest) approvedAccounts() (map[string]CloseManifest, error) {
	if len(m.Accounts) > maxProjectCloseAccounts {
		return nil, ErrProjectCloseAccountLimit
	}
	if len(m.Accounts) == 0 {
		return nil, ErrInvalid
	}
	approved := make(map[string]CloseManifest, len(m.Accounts))
	for _, account := range m.Accounts {
		plan := CloseManifest{Version: m.Version, Tenant: m.Tenant, Project: m.Project, Period: m.Period, Source: m.Source,
			Account: account.Account, Provider: account.Provider, Revision: account.Revision, ReportSHA256: account.ReportSHA256,
			PullEvidence: account.PullEvidence, Totals: account.Totals}
		if _, exists := approved[plan.Account]; exists || !plan.valid() {
			return nil, ErrInvalid
		}
		approved[plan.Account] = plan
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
		for _, account := range snapshot.Accounts {
			plan, exists := approved[account.Account]
			entry, err := verifyProjectCloseAccount(ctx, tx, account, plan, exists, budget)
			if err != nil {
				return err
			}
			result.Accounts = append(result.Accounts, entry)
			result.Passed = result.Passed && entry.Issue == "" && entry.Report != nil && entry.Report.Passed
			delete(approved, account.Account)
		}
		for _, account := range m.Accounts {
			if _, unknown := approved[account.Account]; unknown {
				result.Accounts = append(result.Accounts, ProjectCloseAccountResult{Account: account.Account, Issue: "account_not_eligible"})
				result.Passed = false
			}
		}
		return nil
	})
	if err != nil {
		return ProjectCloseReport{}, err
	}
	return result, nil
}

func verifyProjectCloseAccount(ctx context.Context, tx *sql.Tx, account ProjectReportAccount,
	plan CloseManifest, approved bool, budget *archiveReplayBudget,
) (ProjectCloseAccountResult, error) {
	result := ProjectCloseAccountResult{Account: account.Account, CurrentReport: account.Report}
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
			return ProjectCloseAccountResult{}, err
		} else {
			report := compareApprovedClose(plan, archived)
			result.Report = &report
		}
	}
	return result, nil
}
