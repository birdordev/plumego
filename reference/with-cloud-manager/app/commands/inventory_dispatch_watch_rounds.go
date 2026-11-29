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
	Outcome     string    `json:"outcome,omitempty"`
	FinishedAt  time.Time `json:"finished_at"`
	CommittedBy time.Time `json:"committed_by"`
}

func collectWatchRound(line []byte, options dispatchStatsOptions, rounds map[dispatchClaimKey]dispatchWatchRound, failed bool) error {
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
	if (failed && record.Outcome != "failure" && record.Outcome != "throttled") || (!failed && record.Outcome != "") {
		return errors.New("invalid workload watch round outcome")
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

type watchRoundCounts struct {
	successful, failed int
}

func countMatchedWatchRounds(claims map[dispatchClaimKey]dispatchClaim, rounds map[dispatchClaimKey]dispatchWatchRound) (watchRoundCounts, error) {
	var counts watchRoundCounts
	for key, round := range rounds {
		claim, ok := claims[key]
		if !ok {
			continue
		}
		if round.DispatchCohort != claim.DispatchCohort || round.Account != claim.Account || round.FinishedAt.Before(claim.ClaimedAt) {
			return watchRoundCounts{}, errors.New("workload watch round does not match the committed claim")
		}
		if round.Outcome != "" {
			counts.failed++
		} else {
			counts.successful++
		}
	}
	return counts, nil
}
