package commands

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type dispatchWatchRound struct {
	dispatchClaimKey
	DispatchCohort
	Account            string                              `json:"account"`
	ControllerRevision string                              `json:"controller_revision"`
	Outcome            string                              `json:"outcome,omitempty"`
	FinishedAt         time.Time                           `json:"finished_at"`
	CommittedBy        time.Time                           `json:"committed_by"`
	SnapshotID         string                              `json:"snapshot_id"`
	SnapshotObservedAt time.Time                           `json:"snapshot_observed_at"`
	IdentitiesSHA256   string                              `json:"workload_identities_sha256"`
	ClusterVersion     inventory.ClusterVersionObservation `json:"cluster_version"`
}

func collectWatchRound(line []byte, options dispatchStatsOptions, rounds map[dispatchClaimKey]dispatchWatchRound, failed bool) error {
	var record struct {
		dispatchWatchRound
		Schema int `json:"schema_version"`
	}
	if err := json.Unmarshal(line, &record); err != nil || record.Schema != 1 || record.ScheduleID < 1 || record.Fence < 1 ||
		!validDispatchStatsLabel(record.Tenant) || !validDispatchStatsLabel(record.Provider) ||
		!validDispatchStatsLabel(record.Account) || record.FinishedAt.IsZero() ||
		(record.ControllerRevision != "" && !models.ValidBuildRevision(record.ControllerRevision)) ||
		record.CommittedBy.IsZero() || record.CommittedBy.Before(record.FinishedAt) {
		return errors.New("invalid workload watch round")
	}
	if (failed && record.Outcome != "failure" && record.Outcome != "throttled") || (!failed && record.Outcome != "") {
		return errors.New("invalid workload watch round outcome")
	}
	if record.SnapshotID != "" || !record.SnapshotObservedAt.IsZero() || record.IdentitiesSHA256 != "" {
		if failed || !models.ValidRequestSegment(record.SnapshotID) || record.SnapshotObservedAt.IsZero() ||
			record.SnapshotObservedAt.After(record.CommittedBy) || !validReleaseHex(record.IdentitiesSHA256, sha256.Size) {
			return errors.New("invalid workload watch snapshot evidence")
		}
	}
	version := record.ClusterVersion
	if (version.Version != "" || !version.ObservedAt.IsZero()) && (failed || record.SnapshotID == "" ||
		!provider.ValidClusterVersion(version.Version) || version.ObservedAt.IsZero() || version.ObservedAt.After(record.FinishedAt)) {
		return errors.New("invalid workload watch cluster version evidence")
	}
	if !options.includes(record.ScheduleID, record.CommittedBy) {
		return nil
	}
	record.FinishedAt = record.FinishedAt.UTC()
	record.CommittedBy = record.CommittedBy.UTC()
	record.SnapshotObservedAt = record.SnapshotObservedAt.UTC()
	record.ClusterVersion.ObservedAt = record.ClusterVersion.ObservedAt.UTC()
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
		if claim.ControllerRevision != "" && round.ControllerRevision != "" && claim.ControllerRevision != round.ControllerRevision {
			return watchRoundCounts{}, errWatchControllerRevision
		}
		if round.Outcome != "" {
			counts.failed++
		} else {
			counts.successful++
		}
	}
	return counts, nil
}
