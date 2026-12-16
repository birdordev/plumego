package localruntime

import (
	"slices"
	"time"
)

const ContainerMonitorMigration = "0384_container_monitor"
const ContainerRuntimeMigration = "0387_container_runtime"
const maxMonitoredContainers = 128
const maxContainerReport = 256 << 10

type ContainerReport struct {
	At         time.Time             `json:"at"`
	Identity   string                `json:"identity"`
	Colima     string                `json:"colima,omitempty"`
	Runtime    string                `json:"runtime,omitempty"`
	Namespace  string                `json:"namespace,omitempty"`
	Containers *[]MonitoredContainer `json:"containers,omitempty"`
	Logs       bool                  `json:"logs,omitempty"`
}

type MonitoredContainer struct {
	ID        string           `json:"id"`
	Name      string           `json:"name"`
	Project   string           `json:"compose_project,omitempty"`
	Service   string           `json:"compose_service,omitempty"`
	ImageID   string           `json:"image_id,omitempty"`
	State     string           `json:"state"`
	Health    string           `json:"health"`
	Created   time.Time        `json:"created_at"`
	Started   *time.Time       `json:"started_at,omitempty"`
	Restarts  int              `json:"restarts"`
	ExitCode  *int             `json:"exit_code,omitempty"`
	OOMKilled bool             `json:"oom_killed,omitempty"`
	Usage     *ContainerSample `json:"usage,omitempty"`
}

type ContainerSample struct {
	At     time.Time `json:"at"`
	CPU    *int64    `json:"cpu_milli,omitempty"`
	Memory *int64    `json:"memory_bytes,omitempty"`
	RX     *int64    `json:"rx_bytes_per_second,omitempty"`
	TX     *int64    `json:"tx_bytes_per_second,omitempty"`
}

type ContainerSource struct {
	Connector string     `json:"connector"`
	Engine    string     `json:"engine"`
	Colima    string     `json:"colima,omitempty"`
	Runtime   string     `json:"runtime"`
	Namespace string     `json:"namespace,omitempty"`
	Status    string     `json:"status"`
	Observed  *time.Time `json:"observed_at,omitempty"`
	Logs      bool       `json:"logs_available"`
}

type ContainerSourcePage struct {
	Items []ContainerSource `json:"items"`
	Next  string            `json:"next,omitempty"`
}

type ContainerPage struct {
	Source    ContainerSource      `json:"source"`
	Items     []MonitoredContainer `json:"items"`
	Next      string               `json:"next,omitempty"`
	Projects  []string             `json:"projects"`
	Total     int                  `json:"total"`
	Running   int                  `json:"running"`
	Unhealthy int                  `json:"unhealthy"`
	Stopped   int                  `json:"stopped"`
	Measured  int                  `json:"measured"`
	Usage     *ContainerSample     `json:"usage,omitempty"`
}

type ContainerEvent struct {
	At   time.Time `json:"at"`
	Code string    `json:"code"`
}

type ContainerSeries struct {
	Points []ContainerSample `json:"points"`
	Step   int               `json:"step_seconds"`
}

func (r ContainerReport) valid(now time.Time) bool {
	if !validSHA(r.Identity) || r.Colima != "" && !validLabel.MatchString(r.Colima) ||
		r.At.Before(now.Add(-2*time.Minute)) || r.At.After(now.Add(30*time.Second)) {
		return false
	}
	switch r.Runtime {
	case "", "docker":
		if r.Namespace != "" {
			return false
		}
	case "podman":
		if r.Namespace != "" || r.Colima != "" {
			return false
		}
	case "containerd":
		if r.Colima == "" || !validLabel.MatchString(r.Namespace) {
			return false
		}
	default:
		return false
	}
	if r.Containers == nil {
		return !r.Logs
	}
	if *r.Containers == nil || len(*r.Containers) > maxMonitoredContainers {
		return false
	}
	ids := map[string]bool{}
	for _, item := range *r.Containers {
		if !item.valid(r.At) || ids[item.ID] {
			return false
		}
		ids[item.ID] = true
	}
	return true
}

func (c MonitoredContainer) valid(at time.Time) bool {
	if !validSHA(c.ID) || !validLabel.MatchString(c.Name) || c.Created.IsZero() || c.Created.After(at.Add(30*time.Second)) ||
		c.Started != nil && (c.Started.Before(c.Created) || c.Started.After(at.Add(30*time.Second))) ||
		c.Restarts < 0 || (c.Project == "") != (c.Service == "") || c.Project != "" &&
		(!validLabel.MatchString(c.Project) || !validLabel.MatchString(c.Service)) {
		return false
	}
	if c.ImageID != "" && !validSHA(c.ImageID) {
		return false
	}
	if !slices.Contains([]string{"created", "running", "paused", "restarting", "removing", "exited", "dead", "unknown"}, c.State) ||
		!slices.Contains([]string{"none", "starting", "healthy", "unhealthy"}, c.Health) {
		return false
	}
	return c.Usage == nil || c.Running() && c.Started != nil && c.Usage.valid(*c.Started, at)
}

func (c MonitoredContainer) Running() bool {
	return c.State == "running"
}

func (c MonitoredContainer) Unhealthy() bool {
	return c.Health == "unhealthy" || c.State == "restarting" || c.State == "dead" || c.OOMKilled ||
		c.State == "exited" && c.ExitCode != nil && *c.ExitCode != 0
}

func (s ContainerSample) valid(started, report time.Time) bool {
	if s.At.Before(started) || s.At.Before(report.Add(-time.Minute)) || s.At.After(report.Add(30*time.Second)) {
		return false
	}
	if s.CPU == nil && s.Memory == nil && s.RX == nil && s.TX == nil {
		return false
	}
	for _, value := range []*int64{s.CPU, s.Memory, s.RX, s.TX} {
		if value != nil && (*value < 0 || *value >= 1<<45) {
			return false
		}
	}
	return s.CPU == nil || *s.CPU <= 100000000
}
