package commands

import (
	"encoding/json"
	"errors"
	"time"
)

type dispatchWatchRound struct {
	dispatchClaimKey
	DispatchCohort
	Account     string    `json:"account"`
	FinishedAt  time.Time `json:"finished_at"`
	CommittedBy time.Time `json:"committed_by"`
}

func collectWatchRound(line []byte, options dispatchStatsOptions, rounds map[dispatchClaimKey]dispatchWatchRound) error {
	var record struct {
		dispatchWatchRound
		Schema int `json:"schema_version"`
	}
	if err := json.Unmarshal(line, &record); err != nil || record.Schema != 1 || record.ScheduleID < 1 || record.Fence < 1 ||
		!validDispatchStatsLabel(record.Tenant) || !validDispatchStatsLabel(record.Provider) ||
		!validDispatchStatsLabel(record.Account) || record.FinishedAt.IsZero() ||
		record.CommittedBy.IsZero() || record.CommittedBy.Before(record.FinishedAt) {
		return errors.New("invalid workload watch round")
	}
	if !options.includes(record.ScheduleID, record.CommittedBy) {
		return nil
	}
	record.FinishedAt = record.FinishedAt.UTC()
	record.CommittedBy = record.CommittedBy.UTC()
	if prior, exists := rounds[record.dispatchClaimKey]; exists {
		if prior != record.dispatchWatchRound {
			return errors.New("conflicting workload watch rounds for the same schedule and fence")
		}
		return nil
	}
	if len(rounds) >= maxDispatchStatsClaims {
		return errors.New("workload watch round limit exceeded; use a shorter window")
	}
	rounds[record.dispatchClaimKey] = record.dispatchWatchRound
	return nil
}

func countSuccessfulWatchRounds(claims map[dispatchClaimKey]dispatchClaim, rounds map[dispatchClaimKey]dispatchWatchRound) (int, error) {
	var successes int
	for key, round := range rounds {
		claim, ok := claims[key]
		if !ok {
			continue
		}
		if round.DispatchCohort != claim.DispatchCohort || round.Account != claim.Account || round.FinishedAt.Before(claim.ClaimedAt) {
			return 0, errors.New("workload watch round does not match the committed claim")
		}
		successes++
	}
	return successes, nil
}
