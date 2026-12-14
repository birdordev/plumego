package localruntime

import (
	"regexp"
	"strings"
)

const maxHostProcesses = 32
const maxProcessPID = 1<<31 - 1

var hostProcessName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@+-]{0,14}$`)

type HostProcessSnapshot struct {
	State     string        `json:"state"`
	Truncated bool          `json:"truncated"`
	Items     []HostProcess `json:"items"`
}

type HostProcess struct {
	PID         int64          `json:"pid"`
	StartTicks  int64          `json:"start_ticks"`
	Name        string         `json:"name"`
	State       string         `json:"state"`
	Threads     int64          `json:"threads"`
	RSSBytes    int64          `json:"rss_bytes"`
	CPUMilli    *int64         `json:"cpu_milli,omitempty"`
	Termination *OperationPlan `json:"termination,omitempty"`
}

func (s HostProcessSnapshot) valid() bool {
	switch s.State {
	case "complete", "partial":
	case "unavailable":
		return s.Items != nil && len(s.Items) == 0 && !s.Truncated
	default:
		return false
	}
	if s.Items == nil || len(s.Items) > maxHostProcesses {
		return false
	}
	seen := make(map[int64]struct{}, len(s.Items))
	for _, item := range s.Items {
		if _, exists := seen[item.PID]; exists || !item.valid() || !item.matchesTermination() {
			return false
		}
		seen[item.PID] = struct{}{}
	}
	return true
}

func (p HostProcess) valid() bool {
	return p.PID > 0 && p.PID <= maxProcessPID && hostProcessName.MatchString(p.Name) &&
		len(p.State) == 1 && strings.Contains("RSDZTtXxKWPI", p.State) &&
		p.Threads >= 1 && hostValues(p.StartTicks, p.Threads, p.RSSBytes) &&
		(p.CPUMilli == nil || *p.CPUMilli >= 0 && *p.CPUMilli <= 100_000_000)
}
