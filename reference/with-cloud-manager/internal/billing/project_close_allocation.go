package billing

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
)

const maxProjectCloseAllocationControls = maxProjectCloseAccounts * (maxAllocationCenters + 1) * 64

// 在单份账单的最大整数位数上，为最多 64 个账号的合计预留两位。
var projectCloseAmountFormat = regexp.MustCompile(`^[+-]?[0-9]{1,34}(\.[0-9]{1,12})?$`)

type ProjectCloseAllocationApproval struct {
	Revision     int64  `json:"revision,string"`
	PolicySHA256 string `json:"policy_sha256"`
}

type ProjectCloseAllocationControl struct {
	Center string `json:"center"`
	CloseControl
}

type ProjectCloseAllocationResult struct {
	VerifiedAccounts int                           `json:"verified_accounts"`
	Totals           []ProjectCloseAllocationTotal `json:"totals"`
	Issue            string                        `json:"issue,omitempty"`
	Passed           bool                          `json:"passed"`
}

type ProjectCloseAllocationTotal struct {
	Center            string  `json:"center"`
	ExpectedBilled    *string `json:"expected_billed_cost,omitempty"`
	ExpectedEffective *string `json:"expected_effective_cost,omitempty"`
	CloseCurrency
}

func (a *ProjectCloseAllocationApproval) valid(version int) bool {
	if version == 1 {
		return a == nil
	}
	return a != nil && a.Revision > 0 && digestPattern.MatchString(a.PolicySHA256)
}

func (m ProjectCloseManifest) validAllocationControls() bool {
	switch m.Version {
	case 1:
		return m.AllocationTotals == nil
	case 2:
		if len(m.AllocationTotals) == 0 || len(m.AllocationTotals) > maxProjectCloseAllocationControls {
			return false
		}
	default:
		return false
	}
	seen := make(map[centerKey]bool, len(m.AllocationTotals))
	for _, total := range m.AllocationTotals {
		key := centerKey{currency: total.Currency, center: total.Center}
		if seen[key] || !currencyCode.MatchString(total.Currency) || !centerID.MatchString(total.Center) ||
			!projectCloseAmountFormat.MatchString(total.Billed) ||
			(total.Effective != nil && !projectCloseAmountFormat.MatchString(*total.Effective)) {
			return false
		}
		seen[key] = true
	}
	return true
}

func verifyProjectCloseAllocation(ctx context.Context, tx *sql.Tx, report reportEntry, result ProjectCloseAccountResult,
	approved ProjectCloseAllocationApproval,
) (ProjectCloseAccountResult, *Allocation, error) {
	entry, err := selectAllocation(ctx, tx, report, 0)
	if errors.Is(err, ErrNotFound) {
		result.Issue = "current_allocation_missing"
		return result, nil, nil
	}
	if err != nil {
		return result, nil, err
	}
	result.CurrentAllocation = &ProjectCloseAllocationApproval{Revision: entry.value.Revision, PolicySHA256: entry.value.PolicyDigest}
	switch {
	case entry.value.Revision != approved.Revision:
		result.Issue = "allocation_revision_mismatch"
	case entry.value.PolicyDigest != approved.PolicySHA256:
		result.Issue = "allocation_policy_mismatch"
	default:
		policy, err := readArchivedAllocationPolicy(entry)
		if err == nil {
			var replay AllocationReplay
			replay, err = verifyAllocationProjection(ctx, tx, report, entry, policy)
			if err == nil {
				return result, &replay.Allocation, nil
			}
		}
		if !errors.Is(err, ErrCorrupt) {
			return result, nil, err
		}
		result.Issue = "allocation_archive_unverified"
	}
	return result, nil, nil
}

func verifyProjectAllocationTotals(approved []ProjectCloseAllocationControl, allocations []Allocation,
	eligible, expected int,
) (*ProjectCloseAllocationResult, error) {
	result := &ProjectCloseAllocationResult{VerifiedAccounts: len(allocations), Totals: []ProjectCloseAllocationTotal{}}
	if eligible == 0 || eligible != expected || len(allocations) != eligible {
		result.Issue = "allocation_coverage_unverified"
		return result, nil
	}

	amounts := make(map[centerKey]*allocationAmounts)
	for _, allocation := range allocations {
		for _, total := range allocation.Totals {
			key := centerKey{currency: total.Currency, center: total.Center}
			if amounts[key] == nil {
				amounts[key] = new(allocationAmounts)
			}
			if err := amounts[key].add(allocationLine{billed: total.Billed, effective: total.Effective}); err != nil {
				return nil, err
			}
		}
	}
	totals := allocationTotals(amounts)
	observed := make(map[centerKey]AllocationTotal, len(totals))
	for _, total := range totals {
		observed[centerKey{currency: total.Currency, center: total.Center}] = total
	}
	result.Passed = true
	result.Totals = make([]ProjectCloseAllocationTotal, 0, max(len(approved), len(totals)))
	for _, expected := range approved {
		key := centerKey{currency: expected.Currency, center: expected.Center}
		actual, found := observed[key]
		comparison := verifyCloseCurrency(expected.CloseControl, Total{Currency: actual.Currency, Billed: actual.Billed, Effective: actual.Effective}, found)
		if !found {
			comparison.Issues = []string{"cost_center_missing"}
		}
		result.Passed = result.Passed && len(comparison.Issues) == 0
		result.Totals = append(result.Totals, ProjectCloseAllocationTotal{Center: expected.Center, ExpectedBilled: &expected.Billed,
			ExpectedEffective: expected.Effective, CloseCurrency: comparison})
		delete(observed, key)
	}
	for _, total := range totals {
		if _, unknown := observed[centerKey{currency: total.Currency, center: total.Center}]; unknown {
			result.Totals = append(result.Totals, ProjectCloseAllocationTotal{Center: total.Center,
				CloseCurrency: CloseCurrency{Currency: total.Currency, Billed: total.Billed, Effective: total.Effective, Issues: []string{"cost_center_unapproved"}}})
			result.Passed = false
		}
	}
	return result, nil
}
