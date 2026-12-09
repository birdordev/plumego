package localruntime

import "time"

type Utilization struct {
	Source      string    `json:"source"`
	MeasuredAt  time.Time `json:"measured_at"`
	WindowMS    int64     `json:"window_ms"`
	CPUMilli    int64     `json:"cpu_milli"`
	MemoryBytes int64     `json:"memory_bytes"`
}

func (u Utilization) ValidFor(kind string) bool {
	sourceOK := kind == "container" && u.Source == "docker-engine" ||
		kind == "kubernetes-node" && u.Source == "kubernetes-metrics" ||
		kind == "linux-host" && u.Source == "linux-proc" ||
		(kind == "colima-profile" || kind == "lima-vm") && u.Source == "vm-guest"
	return sourceOK && !u.MeasuredAt.IsZero() && u.MeasuredAt.Year() >= 2000 && u.MeasuredAt.Year() < 2200 &&
		u.WindowMS >= 1 && u.WindowMS <= int64((5*time.Minute)/time.Millisecond) &&
		u.CPUMilli >= 0 && u.CPUMilli <= 100000000 && u.MemoryBytes >= 0 && u.MemoryBytes < 1<<53
}
