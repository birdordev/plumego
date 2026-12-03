package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/migrations"
)

type ProjectAllocationQuery struct {
	Tenant, Project, Period, Source, Currency, Provider string
	AfterAccount, AfterCenter                           string
	Limit                                               int
}

func (q ProjectAllocationQuery) Valid() bool {
	_, monthOK := billingMonth(q.Period)
	return monthOK && validID(q.Tenant) && validID(q.Project) && (q.Source == Native || q.Source == Focus) &&
		currencyCode.MatchString(q.Currency) && (q.Provider == "" || focusProvider(q.Provider) != "") &&
		(q.AfterAccount == "" || validID(q.AfterAccount)) && (q.AfterCenter == "" || centerID.MatchString(q.AfterCenter)) &&
		q.Limit >= 1 && q.Limit <= 100
}

type ProjectAllocationSummary struct {
	AsOf        time.Time                  `json:"as_of"`
	Period      string                     `json:"period"`
	Source      string                     `json:"source"`
	Currency    string                     `json:"currency"`
	Provider    string                     `json:"provider,omitempty"`
	Coverage    ProjectAllocationCoverage  `json:"coverage"`
	Accounts    []ProjectAllocationAccount `json:"accounts"`
	Centers     []ProjectAllocationCenter  `json:"centers"`
	NextAccount string                     `json:"next_account,omitempty"`
	NextCenter  string                     `json:"next_center,omitempty"`
}

type ProjectAllocationCoverage struct {
	Eligible     int64   `json:"eligible_accounts"`
	Published    int64   `json:"published_accounts"`
	WithCurrency int64   `json:"currency_accounts"`
	Allocated    int64   `json:"allocated_accounts"`
	Inconsistent int64   `json:"inconsistent_accounts"`
	Reported     *string `json:"reported_billed_cost,omitempty"`
	AllocatedSum *string `json:"allocated_billed_cost,omitempty"`
	Complete     bool    `json:"complete"`
}

type ProjectAllocationAccount struct {
	Account    string                      `json:"account"`
	Provider   string                      `json:"provider"`
	State      string                      `json:"state"`
	Billed     *string                     `json:"billed_cost,omitempty"`
	Report     *ProjectReportReference     `json:"report,omitempty"`
	Allocation *ProjectAllocationReference `json:"allocation,omitempty"`
}

type ProjectAllocationReference struct {
	Revision     string `json:"revision"`
	PolicyDigest string `json:"policy_sha256"`
}

type ProjectAllocationCenter struct {
	Center    string  `json:"center"`
	Accounts  int64   `json:"accounts"`
	Billed    string  `json:"billed_cost"`
	Effective *string `json:"effective_cost,omitempty"`
	List      *string `json:"list_cost,omitempty"`
}

func (s Store) ReadProjectAllocationSummary(ctx context.Context, token string, q ProjectAllocationQuery) (ProjectAllocationSummary, error) {
	if !q.Valid() {
		return ProjectAllocationSummary{}, ErrInvalid
	}
	report := ProjectAllocationSummary{Period: q.Period, Source: q.Source, Currency: q.Currency, Provider: q.Provider}
	err := dbutil.WithTransaction(ctx, s.db, readOnly(), func(tx *sql.Tx) error {
		if _, err := authorizeBilling(ctx, tx, token, Key{Tenant: q.Tenant, Project: q.Project}); err != nil {
			return err
		}
		return readProjectAllocationSnapshot(ctx, tx, q, &report)
	})
	if err != nil {
		return ProjectAllocationSummary{}, err
	}
	coverage := &report.Coverage
	coverage.Complete = coverage.Eligible > 0 && coverage.Published == coverage.Eligible && coverage.Allocated == coverage.WithCurrency
	if len(report.Accounts) > q.Limit {
		report.Accounts = report.Accounts[:q.Limit]
		report.NextAccount = report.Accounts[q.Limit-1].Account
	}
	if len(report.Centers) > q.Limit {
		report.Centers = report.Centers[:q.Limit]
		report.NextCenter = report.Centers[q.Limit-1].Center
	}
	return report, nil
}

func readProjectAllocationSnapshot(ctx context.Context, tx *sql.Tx, q ProjectAllocationQuery, report *ProjectAllocationSummary) error {
	var coverage, accounts, centers []byte
	err := tx.QueryRowContext(ctx, migrations.ProjectAllocationSummary(), q.Tenant, q.Project,
		q.Period+"-01", q.Source, q.Currency, q.Provider, q.AfterAccount, q.AfterCenter, q.Limit+1).
		Scan(&report.AsOf, &coverage, &accounts, &centers)
	if err != nil {
		return err
	}
	for _, item := range []struct {
		data []byte
		dest any
	}{{coverage, &report.Coverage}, {accounts, &report.Accounts}, {centers, &report.Centers}} {
		if err := json.Unmarshal(item.data, item.dest); err != nil {
			return err
		}
	}
	return nil
}
