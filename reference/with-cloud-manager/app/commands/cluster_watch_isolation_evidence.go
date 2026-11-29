package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strconv"
)

func (r *watchIsolationReport) readDispatch(ctx context.Context, capture io.Reader) error {
	digest := sha256.New()
	window := dispatchStatsOptions{from: r.FaultStartedAt, until: r.RecoveryDeadline, workloadWatch: true}
	rounds := make(map[dispatchClaimKey]dispatchWatchRound)
	claims, _, err := readDispatchClaims(ctx, window, io.TeeReader(capture, digest), rounds)
	if err != nil {
		return err
	}
	r.DispatchLogSHA256 = hex.EncodeToString(digest.Sum(nil))
	healthyID, err := strconv.ParseInt(r.Healthy.ScheduleID, 10, 64)
	if err != nil {
		return err
	}
	affectedID, err := strconv.ParseInt(r.Affected.ScheduleID, 10, 64)
	if err != nil {
		return err
	}
	cohort := DispatchCohort{Tenant: r.Tenant, Provider: r.Provider}
	for _, claim := range claims {
		if (claim.ScheduleID == healthyID || claim.ScheduleID == affectedID) &&
			(claim.DispatchCohort != cohort || claim.Account != r.Account) {
			return errors.New("watch dispatch claim is outside the approved account scope")
		}
	}
	for _, round := range rounds {
		if (round.ScheduleID == healthyID || round.ScheduleID == affectedID) &&
			(round.DispatchCohort != cohort || round.Account != r.Account) {
			return errors.New("committed watch round is outside the approved account scope")
		}
	}

	fault := dispatchStatsOptions{from: r.FaultStartedAt, until: r.FaultEndedAt, scheduleID: healthyID}
	r.HealthyWait, r.HealthySuccessfulRounds, err = watchIsolationWindow(fault, claims, rounds)
	if err != nil {
		return err
	}
	fault.scheduleID = affectedID
	for _, claim := range claims {
		if fault.includes(claim.ScheduleID, claim.ClaimedAt) {
			r.AffectedClaims++
		}
	}
	recovery := dispatchStatsOptions{from: r.FaultEndedAt, until: r.RecoveryDeadline, scheduleID: affectedID}
	_, r.RecoveryRounds, err = watchIsolationWindow(recovery, claims, rounds)
	if err != nil {
		return err
	}
	if r.HealthySuccessfulRounds < r.HealthyMinRounds {
		r.Issues = append(r.Issues, "healthy_successful_rounds_below_minimum")
	}
	if r.HealthyWait.P95 > r.HealthyMaxWait {
		r.Issues = append(r.Issues, "healthy_p95_above_maximum")
	}
	if r.AffectedClaims == 0 {
		r.Issues = append(r.Issues, "affected_fault_window_claim_missing")
	}
	if r.RecoveryRounds == 0 {
		r.Issues = append(r.Issues, "affected_recovery_round_missing")
	}
	return nil
}

func watchIsolationWindow(window dispatchStatsOptions, claims map[dispatchClaimKey]dispatchClaim,
	rounds map[dispatchClaimKey]dispatchWatchRound,
) (DispatchWaitStats, int, error) {
	read := make(map[dispatchClaimKey]dispatchClaim)
	published := make(map[dispatchClaimKey]dispatchWatchRound)
	var waits []int64
	for key, claim := range claims {
		if window.includes(claim.ScheduleID, claim.ClaimedAt) {
			read[key] = claim
			waits = append(waits, claim.ClaimedAt.Sub(claim.DueAt).Milliseconds())
		}
	}
	for key, round := range rounds {
		if window.includes(round.ScheduleID, round.CommittedBy) {
			published[key] = round
		}
	}
	successes, err := countSuccessfulWatchRounds(read, published)
	return summarizeDispatchWaits(waits), successes, err
}
