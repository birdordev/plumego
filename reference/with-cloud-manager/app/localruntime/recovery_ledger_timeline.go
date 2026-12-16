package localruntime

import "time"

type recoveryLedgerTimeline struct {
	RecoveryPointAt time.Time `json:"recovery_point_at,omitzero"`
	WindowStart     time.Time `json:"window_start,omitzero"`
	WindowEnd       time.Time `json:"window_end,omitzero"`
	ReplayCutoffAt  time.Time `json:"replay_cutoff_at,omitzero"`
	LastCommitAt    time.Time `json:"last_commit_at,omitzero"`
	FailureAt       time.Time `json:"failure_at,omitzero"`
	ReferenceAt     time.Time `json:"reference_at,omitzero"`
	StartedAt       time.Time `json:"started_at,omitzero"`
}

type recoveryPlanTimes struct {
	RecoveryPointAt time.Time `json:"recovery_point_at"`
	WindowStart     time.Time `json:"window_start"`
	WindowEnd       time.Time `json:"window_end"`
	RecoverUntil    time.Time `json:"recover_until"`
	LastCommitAt    time.Time `json:"last_commit_at"`
	FailureAt       time.Time `json:"failure_at"`
}

func (p recoveryPlanTimes) timeline(kind string) recoveryLedgerTimeline {
	timeline := recoveryLedgerTimeline{FailureAt: p.FailureAt.UTC()}
	switch kind {
	case pvcRecoveryKind, keeperApprovalKind:
		timeline.RecoveryPointAt = p.RecoveryPointAt.UTC()
	case chRestoreKind, cacheAOFRestoreKind:
		timeline.WindowStart, timeline.WindowEnd = p.WindowStart.UTC(), p.WindowEnd.UTC()
	case postgresPITRKind:
		timeline.ReplayCutoffAt = p.RecoverUntil.UTC()
	case mysqlPITRKind:
		timeline.ReplayCutoffAt = p.LastCommitAt.UTC()
	}
	return timeline
}

func (e *recoveryLedgerEntry) setTimeline(timeline recoveryLedgerTimeline, readBack time.Time) error {
	for _, pair := range [][2]time.Time{
		{timeline.WindowStart, timeline.WindowEnd}, {timeline.WindowEnd, timeline.FailureAt},
		{timeline.RecoveryPointAt, timeline.FailureAt}, {timeline.ReplayCutoffAt, timeline.FailureAt},
		{timeline.LastCommitAt, timeline.ReplayCutoffAt}, {timeline.LastCommitAt, timeline.FailureAt},
		{timeline.FailureAt, readBack}, {timeline.RecoveryPointAt, timeline.ReferenceAt},
		{timeline.ReferenceAt, timeline.StartedAt}, {timeline.StartedAt, readBack},
	} {
		if !pair[0].IsZero() && !pair[1].IsZero() && pair[0].After(pair[1]) {
			return errRecoveryLedgerEvidence
		}
	}
	if timeline != (recoveryLedgerTimeline{}) {
		e.Timeline = &timeline
	}
	return nil
}
