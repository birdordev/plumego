package localruntime

import "regexp"

const maxHostTargets = 8
const maxHostValue = 1<<53 - 1

type HostDetails struct {
	Load            *HostLoad                     `json:"load,omitempty"`
	Tasks           *HostTasks                    `json:"tasks,omitempty"`
	Pressure        map[string]HostPressure       `json:"pressure,omitempty"`
	Processes       *HostProcessSnapshot          `json:"processes,omitempty"`
	Storage         *HostStorage                  `json:"storage,omitempty"`
	Swap            *HostSwap                     `json:"swap,omitempty"`
	Disks           map[string]*HostDiskRate      `json:"disks,omitempty"`
	Interfaces      map[string]*HostInterfaceRate `json:"interfaces,omitempty"`
	Filesystems     map[string]*HostFilesystem    `json:"filesystems,omitempty"`
	Services        map[string]string             `json:"services,omitempty"`
	ServiceRestarts map[string]uint32             `json:"service_restarts,omitempty"`
	ServiceControls []HostServiceControl          `json:"service_controls,omitempty"`
}

type HostLoad struct {
	OneMilli     int64 `json:"one_milli"`
	FiveMilli    int64 `json:"five_milli"`
	FifteenMilli int64 `json:"fifteen_milli"`
}

type HostTasks struct {
	Runnable int64 `json:"runnable"`
	Total    int64 `json:"total"`
}

type HostPressure struct {
	Some *HostPressureWindows `json:"some,omitempty"`
	Full *HostPressureWindows `json:"full,omitempty"`
}

type HostPressureWindows struct {
	TenSecondBPS          int64 `json:"ten_second_bps"`
	SixtySecondBPS        int64 `json:"sixty_second_bps"`
	ThreeHundredSecondBPS int64 `json:"three_hundred_second_bps"`
}

type HostSwap struct {
	UsedBytes  int64 `json:"used_bytes"`
	TotalBytes int64 `json:"total_bytes"`
}

type HostDiskRate struct {
	ReadBytesPerSecond  int64  `json:"read_bytes_per_second"`
	WriteBytesPerSecond int64  `json:"write_bytes_per_second"`
	ReadOpsPerSecond    *int64 `json:"read_ops_per_second,omitempty"`
	WriteOpsPerSecond   *int64 `json:"write_ops_per_second,omitempty"`
	ReadLatencyUS       *int64 `json:"read_latency_us,omitempty"`
	WriteLatencyUS      *int64 `json:"write_latency_us,omitempty"`
	BusyBPS             *int64 `json:"busy_bps,omitempty"`
}

type HostInterfaceRate struct {
	ReceiveBytesPerSecond    int64  `json:"receive_bytes_per_second"`
	TransmitBytesPerSecond   int64  `json:"transmit_bytes_per_second"`
	ReceiveDropsPerSecond    int64  `json:"receive_drops_per_second"`
	TransmitDropsPerSecond   int64  `json:"transmit_drops_per_second"`
	ReceivePacketsPerSecond  *int64 `json:"receive_packets_per_second,omitempty"`
	TransmitPacketsPerSecond *int64 `json:"transmit_packets_per_second,omitempty"`
	ReceiveErrorsPerSecond   *int64 `json:"receive_errors_per_second,omitempty"`
	TransmitErrorsPerSecond  *int64 `json:"transmit_errors_per_second,omitempty"`
}

type HostFilesystem struct {
	UsedBytes      int64 `json:"used_bytes"`
	AvailableBytes int64 `json:"available_bytes"`
	TotalBytes     int64 `json:"total_bytes"`
	UsedInodes     int64 `json:"used_inodes"`
	TotalInodes    int64 `json:"total_inodes"`
}

var hostServiceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]{0,119}\.service$`)

func validServiceState(state string) bool {
	switch state {
	case "active", "inactive", "failed", "activating", "deactivating", "reloading", "maintenance", "refreshing", "unavailable", "unknown":
		return true
	default:
		return false
	}
}

func hostValues(values ...int64) bool {
	for _, value := range values {
		if value < 0 || value > maxHostValue {
			return false
		}
	}
	return true
}

func optionalHostValues(values ...*int64) bool {
	for _, value := range values {
		if value != nil && !hostValues(*value) {
			return false
		}
	}
	return true
}

func validHostTargets[T any](values map[string]T, valid func(T) bool) bool {
	if len(values) > maxHostTargets {
		return false
	}
	for name, value := range values {
		if !validLabel.MatchString(name) || !valid(value) {
			return false
		}
	}
	return true
}

func (h HostDetails) valid() bool {
	if h.Load != nil && !hostValues(h.Load.OneMilli, h.Load.FiveMilli, h.Load.FifteenMilli) {
		return false
	}
	if h.Swap != nil && (!hostValues(h.Swap.TotalBytes, h.Swap.UsedBytes) || h.Swap.UsedBytes > h.Swap.TotalBytes) {
		return false
	}
	if h.Tasks != nil && !h.Tasks.valid() || !validHostPressure(h.Pressure) {
		return false
	}
	if h.Processes != nil && !h.Processes.valid() {
		return false
	}
	if h.Storage != nil && !h.Storage.valid() {
		return false
	}
	if len(h.Services) > maxHostTargets || len(h.ServiceRestarts) > len(h.Services) {
		return false
	}
	for name, state := range h.Services {
		if !hostServiceName.MatchString(name) || !validServiceState(state) {
			return false
		}
	}
	for name := range h.ServiceRestarts {
		if state := h.Services[name]; state == "" || state == "unknown" || state == "unavailable" {
			return false
		}
	}
	return validHostTargets(h.Disks, func(d *HostDiskRate) bool {
		return d == nil || hostValues(d.ReadBytesPerSecond, d.WriteBytesPerSecond) &&
			optionalHostValues(d.ReadOpsPerSecond, d.WriteOpsPerSecond, d.ReadLatencyUS, d.WriteLatencyUS, d.BusyBPS) &&
			(d.BusyBPS == nil || *d.BusyBPS <= 10_000)
	}) && validHostTargets(h.Interfaces, func(n *HostInterfaceRate) bool {
		return n == nil || hostValues(n.ReceiveBytesPerSecond, n.TransmitBytesPerSecond, n.ReceiveDropsPerSecond, n.TransmitDropsPerSecond) &&
			optionalHostValues(n.ReceivePacketsPerSecond, n.TransmitPacketsPerSecond, n.ReceiveErrorsPerSecond, n.TransmitErrorsPerSecond)
	}) && validHostTargets(h.Filesystems, func(f *HostFilesystem) bool {
		return f == nil || hostValues(f.TotalBytes, f.UsedBytes, f.AvailableBytes, f.TotalInodes, f.UsedInodes) &&
			f.UsedBytes+f.AvailableBytes <= f.TotalBytes && f.UsedInodes <= f.TotalInodes
	})
}
