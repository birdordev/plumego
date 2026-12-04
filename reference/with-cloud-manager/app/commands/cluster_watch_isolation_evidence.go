package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"

	"with-cloud-manager/internal/controller"
)

var errWatchControllerRevision = errors.New("workload watch controller build revision was not verified")
var errWatchClusterVersion = errors.New("workload watch parent cluster version was not verified")

func (r *watchIsolationReport) readDispatch(ctx context.Context, capture io.Reader, expectedDigest string) error {
	digest := sha256.New()
	window := dispatchStatsOptions{from: r.FaultStartedAt, until: r.RecoveryDeadline, workloadWatch: true}
	rounds := make(map[dispatchClaimKey]dispatchWatchRound)
	claims, _, err := readDispatchClaims(ctx, window, io.TeeReader(capture, digest), rounds)
	if err != nil {
		return err
	}
	r.DispatchLogSHA256 = hex.EncodeToString(digest.Sum(nil))
	healthyID, err := controller.ParseScheduleID(r.Healthy.ScheduleID)
	if err != nil {
		return err
	}
	affectedID, err := controller.ParseScheduleID(r.Affected.ScheduleID)
	if err != nil {
		return err
	}
	cohort := DispatchCohort{Tenant: r.Tenant, Provider: r.Provider}
	sites := map[int64]watchIsolationSite{healthyID: r.Healthy, affectedID: r.Affected}
	for _, claim := range claims {
		site, relevant := sites[claim.ScheduleID]
		if !relevant {
			continue
		}
		if claim.DispatchCohort != cohort || claim.Account != r.scope(site).Account {
			return errors.New("watch dispatch claim is outside the approved account scope")
		}
		if r.ControllerRevision != "" && claim.ControllerRevision != r.ControllerRevision {
			return errWatchControllerRevision
		}
	}
	for _, round := range rounds {
		site, relevant := sites[round.ScheduleID]
		if !relevant {
			continue
		}
		if round.DispatchCohort != cohort || round.Account != r.scope(site).Account {
			return errors.New("committed watch round is outside the approved account scope")
		}
		if r.ControllerRevision != "" && round.ControllerRevision != r.ControllerRevision {
			return errWatchControllerRevision
		}
		if round.Outcome == "" && !r.approvedClusterVersion(site, &round.ClusterVersion, round.FinishedAt) {
			return errWatchClusterVersion
		}
	}

	fault := dispatchStatsOptions{from: r.FaultStartedAt, until: r.FaultEndedAt, scheduleID: healthyID}
	healthyWait, healthyRounds, err := watchIsolationWindow(fault, claims, rounds)
	if err != nil {
		return err
	}
	fault.scheduleID = affectedID
	affectedWait, affectedRounds, err := watchIsolationWindow(fault, claims, rounds)
	if err != nil {
		return err
	}
	recovery := dispatchStatsOptions{from: r.FaultEndedAt, until: r.RecoveryDeadline, scheduleID: affectedID}
	_, recoveryRounds, err := watchIsolationWindow(recovery, claims, rounds)
	if err != nil {
		return err
	}
	r.HealthyWait, r.HealthySuccessfulRounds = healthyWait, healthyRounds.successful
	r.AffectedClaims, r.AffectedFailedRounds, r.RecoveryRounds = affectedWait.Claims, affectedRounds.failed, recoveryRounds.successful
	if r.HealthySuccessfulRounds < r.HealthyMinRounds {
		r.Issues = append(r.Issues, "healthy_successful_rounds_below_minimum")
	}
	if r.HealthyWait.P95 > r.HealthyMaxWait {
		r.Issues = append(r.Issues, "healthy_p95_above_maximum")
	}
	if r.AffectedClaims == 0 {
		r.Issues = append(r.Issues, "affected_fault_window_claim_missing")
	} else if r.AffectedFailedRounds == 0 {
		r.Issues = append(r.Issues, "affected_fault_window_failure_missing")
	}
	if r.RecoveryRounds == 0 {
		r.Issues = append(r.Issues, "affected_recovery_round_missing")
	} else {
		r.RecoveredSnapshot = r.matchRecoverySnapshot(recovery, claims, rounds, expectedDigest)
		if r.RecoveredSnapshot == nil {
			r.Issues = append(r.Issues, "affected_recovery_snapshot_unverified")
		}
	}
	return nil
}

func (r *watchIsolationReport) matchRecoverySnapshot(window dispatchStatsOptions, claims map[dispatchClaimKey]dispatchClaim,
	rounds map[dispatchClaimKey]dispatchWatchRound, expectedDigest string,
) *watchRecoverySnapshot {
	var first *watchRecoverySnapshot
	for key, round := range rounds {
		claim, ok := claims[key]
		if !ok || round.Outcome != "" || round.IdentitiesSHA256 != expectedDigest ||
			!window.includes(round.ScheduleID, round.CommittedBy) || !window.includes(claim.ScheduleID, claim.ClaimedAt) ||
			round.SnapshotObservedAt.Before(r.ObservedSince) {
			continue
		}
		if first == nil || round.CommittedBy.Before(first.CommittedBy) ||
			(round.CommittedBy.Equal(first.CommittedBy) && round.Fence < first.Fence) {
			first = &watchRecoverySnapshot{ID: round.SnapshotID, Fence: round.Fence,
				ObservedAt: round.SnapshotObservedAt, CommittedBy: round.CommittedBy}
			if round.ClusterVersion.Version != "" {
				first.ClusterVersion = &round.ClusterVersion
			}
		}
	}
	return first
}

func watchIsolationWindow(window dispatchStatsOptions, claims map[dispatchClaimKey]dispatchClaim,
	rounds map[dispatchClaimKey]dispatchWatchRound,
) (DispatchWaitStats, watchRoundCounts, error) {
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
	counts, err := countMatchedWatchRounds(read, published)
	return summarizeDispatchWaits(waits), counts, err
}
