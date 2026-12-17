package localruntime

import (
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestProtectionDiagnosticsSeparateAttempts(t *testing.T) {
	now := time.Now().UTC()
	sample := func(start time.Time, state string) *ProtectionObservation {
		return &ProtectionObservation{Status: state, Receipt: &delivery.ProtectionStatus{
			Current: delivery.ProtectionAttempt{StartedAt: start},
		}}
	}
	last := sample(now, "complete")
	for _, item := range []struct {
		previous, current *ProtectionObservation
		changed           bool
	}{
		{nil, last, true},
		{last, sample(now.In(time.FixedZone("local", 3600)), "complete"), false},
		{last, sample(now.Add(time.Hour), "complete"), true},
		{sample(now, "running"), last, true},
	} {
		got := protectionDiagnostics("daily", item.previous, item.current, now)
		if !item.changed && len(got) == 0 {
			continue
		}
		if !item.changed || len(got) != 1 || got[0] != (observedDiagnostic{now, "protection", "daily", "", "schedule_status", "complete"}) {
			t.Fatalf("备份状态变化记录异常 %+v", got)
		}
	}
}
