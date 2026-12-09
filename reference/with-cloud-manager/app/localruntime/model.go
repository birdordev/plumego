package localruntime

import (
	"errors"
	"regexp"
	"time"
)

const (
	MaxResources   = 500
	MaxReportBytes = 256 << 10
)

var (
	ErrInvalid  = errors.New("invalid local connector request")
	ErrConflict = errors.New("local connector state conflicts with the request")
	ErrMissing  = errors.New("local connector does not exist")
)

var validLabel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
var validAssetID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,255}$`)

type Registration struct {
	ID    string `json:"id"`
	Agent string `json:"agent"`
}

type Connector struct {
	Registration
	Status     string     `json:"status"`
	Sequence   int64      `json:"sequence"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
	ObservedAt *time.Time `json:"observed_at,omitempty"`
}

type Page struct {
	Items []Connector `json:"items"`
	Next  string      `json:"next,omitempty"`
}

type Snapshot struct {
	Connector
	Resources []Resource `json:"resources"`
}

type Report struct {
	Sequence  int64       `json:"sequence"`
	Resources *[]Resource `json:"resources,omitempty"`
}

type Resource struct {
	ID          string `json:"id"`
	Parent      string `json:"parent,omitempty"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	State       string `json:"state"`
	Runtime     string `json:"runtime,omitempty"`
	CPU         int64  `json:"cpu,omitempty"`
	MemoryBytes int64  `json:"memory_bytes,omitempty"`
	DiskBytes   int64  `json:"disk_bytes,omitempty"`
}

func (report Report) valid() bool {
	if report.Sequence < 1 {
		return false
	}
	if report.Resources == nil {
		return true
	}
	resources := *report.Resources
	if resources == nil || len(resources) > MaxResources {
		return false
	}
	parents := make(map[string]string, len(resources))
	for _, item := range resources {
		if !item.valid() {
			return false
		}
		if _, exists := parents[item.ID]; exists {
			return false
		}
		parents[item.ID] = item.Parent
	}
	for _, item := range resources {
		id := item.Parent
		for steps := 0; id != ""; steps++ {
			parent, exists := parents[id]
			if !exists || steps >= len(resources) || id == item.ID {
				return false
			}
			id = parent
		}
	}
	return true
}

func (item Resource) valid() bool {
	switch item.Kind {
	case "colima-profile", "lima-vm", "docker-engine", "compose-project", "compose-service", "container", "network", "volume":
	default:
		return false
	}
	switch item.State {
	case "running", "stopped", "degraded", "unknown":
	default:
		return false
	}
	return validAssetID.MatchString(item.ID) && validLabel.MatchString(item.Name) &&
		(item.Runtime == "" || validLabel.MatchString(item.Runtime)) &&
		item.CPU >= 0 && item.MemoryBytes >= 0 && item.DiskBytes >= 0
}
