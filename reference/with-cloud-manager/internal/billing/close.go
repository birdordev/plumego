package billing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
)

// A single report aggregates at most 250,000 rows; each amount allows a 26-digit integer part.
var closeAmountFormat = regexp.MustCompile(`^[+-]?[0-9]{1,32}(\.[0-9]{1,12})?$`)

type CloseManifest struct {
	Version      int                `json:"version"`
	Tenant       string             `json:"tenant"`
	Project      string             `json:"project"`
	Account      string             `json:"account"`
	Period       string             `json:"period"`
	Source       string             `json:"source"`
	Provider     string             `json:"provider"`
	Revision     int64              `json:"revision,string"`
	ReportSHA256 string             `json:"report_sha256"`
	PullEvidence *ClosePullEvidence `json:"pull_evidence,omitempty"`
	Totals       []CloseControl     `json:"totals"`
}

type ClosePullEvidence struct {
	ObservationSHA256 string `json:"observation_sha256"`
	CompletionSHA256  string `json:"completion_sha256,omitempty"`
	ArchiveSHA256     string `json:"archive_sha256,omitempty"`
}

func (e ClosePullEvidence) valid() bool {
	return observationDigest.MatchString(e.ObservationSHA256) && (e.CompletionSHA256 != "" || e.ArchiveSHA256 != "") &&
		(e.CompletionSHA256 == "" || observationDigest.MatchString(e.CompletionSHA256)) &&
		(e.ArchiveSHA256 == "" || observationDigest.MatchString(e.ArchiveSHA256))
}

type CloseControl struct {
	Currency  string  `json:"currency"`
	Billed    string  `json:"billed_cost"`
	Effective *string `json:"effective_cost,omitempty"`
}

type CloseReport struct {
	Approved             CloseManifest      `json:"approved"`
	ReportSHA256         string             `json:"report_sha256"`
	Current              bool               `json:"current"`
	Rows                 int                `json:"rows"`
	Currencies           []CloseCurrency    `json:"currencies"`
	VerifiedPullEvidence *ClosePullEvidence `json:"verified_pull_evidence,omitempty"`
	Issues               []string           `json:"issues"`
	Passed               bool               `json:"passed"`
}

type CloseCurrency struct {
	Currency  string   `json:"currency"`
	Billed    string   `json:"billed_cost,omitempty"`
	Effective *string  `json:"effective_cost,omitempty"`
	Issues    []string `json:"issues"`
}

func (m CloseManifest) valid() bool {
	digest, err := hex.DecodeString(m.ReportSHA256)
	if !m.key().Valid() || m.Version != 1 || m.Revision < 1 || focusProvider(m.Provider) == "" || err != nil || len(digest) != sha256.Size ||
		hex.EncodeToString(digest) != m.ReportSHA256 || len(m.Totals) == 0 || len(m.Totals) > 64 {
		return false
	}
	if m.PullEvidence != nil && !m.PullEvidence.valid() {
		return false
	}
	seen := make(map[string]bool, len(m.Totals))
	for _, total := range m.Totals {
		if !currencyCode.MatchString(total.Currency) || seen[total.Currency] || !closeAmountFormat.MatchString(total.Billed) ||
			(total.Effective != nil && !closeAmountFormat.MatchString(*total.Effective)) {
			return false
		}
		seen[total.Currency] = true
	}
	return true
}

func (m CloseManifest) key() Key {
	return Key{Tenant: m.Tenant, Project: m.Project, Account: m.Account, Period: m.Period, Source: m.Source}
}

func (s Store) VerifyClose(ctx context.Context, m CloseManifest) (CloseReport, error) {
	if !m.valid() {
		return CloseReport{}, ErrInvalid
	}
	archived, err := s.verifyRevision(ctx, m.key(), m.Revision, m.PullEvidence)
	if err != nil {
		return CloseReport{}, err
	}
	return compareApprovedClose(m, archived), nil
}

func compareApprovedClose(m CloseManifest, archived Report) CloseReport {
	result := CloseReport{Approved: m, ReportSHA256: archived.Digest, Current: archived.Current, Rows: archived.Rows,
		Issues: []string{}, Currencies: make([]CloseCurrency, 0, len(m.Totals)), VerifiedPullEvidence: m.PullEvidence}
	if !archived.Current {
		result.Issues = append(result.Issues, "report_superseded")
	}
	if archived.Provider != m.Provider {
		result.Issues = append(result.Issues, "provider_mismatch")
	}
	if archived.Digest != m.ReportSHA256 {
		result.Issues = append(result.Issues, "report_digest_mismatch")
	}
	result.Passed = len(result.Issues) == 0
	observed := make(map[string]Total, len(archived.Totals))
	for _, total := range archived.Totals {
		observed[total.Currency] = total
	}
	for _, expected := range m.Totals {
		actual, present := observed[expected.Currency]
		verification := verifyCloseCurrency(expected, actual, present)
		result.Passed = result.Passed && len(verification.Issues) == 0
		result.Currencies = append(result.Currencies, verification)
		delete(observed, expected.Currency)
	}
	for _, actual := range archived.Totals {
		if _, unapproved := observed[actual.Currency]; unapproved {
			result.Currencies = append(result.Currencies, CloseCurrency{Currency: actual.Currency,
				Billed: actual.Billed, Effective: actual.Effective, Issues: []string{"currency_unapproved"}})
			result.Passed = false
		}
	}
	return result
}

func verifyCloseCurrency(expected CloseControl, actual Total, present bool) CloseCurrency {
	result := CloseCurrency{Currency: expected.Currency, Billed: actual.Billed, Effective: actual.Effective, Issues: []string{}}
	if !present {
		result.Issues = append(result.Issues, "currency_missing")
		return result
	}
	if !closeAmountsEqual(expected.Billed, actual.Billed) {
		result.Issues = append(result.Issues, "billed_cost_mismatch")
	}
	if expected.Effective != nil {
		switch {
		case actual.Effective == nil:
			result.Issues = append(result.Issues, "effective_cost_unavailable")
		case !closeAmountsEqual(*expected.Effective, *actual.Effective):
			result.Issues = append(result.Issues, "effective_cost_mismatch")
		}
	}
	return result
}

func closeAmountsEqual(expected, actual string) bool {
	a, err := decimalAtoms(expected)
	b, actualErr := decimalAtoms(actual)
	return err == nil && actualErr == nil && a.Cmp(b) == 0
}
