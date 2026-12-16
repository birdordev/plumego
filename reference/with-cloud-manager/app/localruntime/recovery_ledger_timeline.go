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

// 截止时间只用于提示等待中的风险。只有站点回读证据可以判定实测超限。
func (e *recoveryLedgerEntry) assessDeadline(asOf time.Time) {
	if e.Timeline == nil || e.Budget == nil || e.Budget.MaxRTOMS <= 0 {
		return
	}
	pending := e.verifiedOutcome() == "pending"
	waiting := false
	start := e.Timeline.FailureAt
	if e.Kind == "site-project-data-restore" {
		start = e.Timeline.StartedAt
		// 授权后等待回执的时间包含站点准备工作，不能用来计算实测 RTO。
		if start.IsZero() && pending {
			start = e.WriteAuthorizedAt
			waiting = true
		}
	}
	if start.IsZero() {
		return
	}
	// 毫秒预算可能超过 time.Duration 的范围，先用秒判断能否表示为 RFC3339。
	seconds := start.Unix() + e.Budget.MaxRTOMS/1000
	nanos := int64(start.Nanosecond()) + (e.Budget.MaxRTOMS%1000)*int64(time.Millisecond)
	deadline := time.Unix(seconds, nanos).UTC()
	if deadline.Year() > 9999 {
		return
	}
	if waiting {
		e.WaitDeadlineAt = deadline
	} else {
		e.RTODeadlineAt = deadline
	}
	if pending && asOf.After(deadline) {
		e.OverdueAsOf = asOf.UTC()
	}
}
