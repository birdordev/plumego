package podmonitor

import (
	"errors"
	"time"

	"with-cloud-manager/internal/provider"
)

const Migration = "0378_pod_monitor"
const BatchSize = 40
const MaxBatchBytes = 256 << 10

var (
	ErrInvalid  = errors.New("invalid pod monitoring request")
	ErrMissing  = errors.New("pod monitoring resource does not exist")
	ErrConflict = errors.New("pod monitoring state changed")
)

type Scope struct {
	published        int64
	HistoryAvailable bool       `json:"history_available"`
	LogAvailable     bool       `json:"log_available"`
	Cluster          string     `json:"cluster"`
	Namespace        string     `json:"namespace"`
	Site             string     `json:"site"`
	Connector        string     `json:"connector"`
	Observed         *time.Time `json:"observed_at,omitempty"`
	Source           string     `json:"source_status"`
}

type Key struct {
	Cluster   string
	Namespace string
}

func (k Key) Valid() bool {
	return provider.ValidWorkloadUID(k.Cluster) && provider.ValidWorkloadNamespace(k.Namespace)
}

type Batch struct {
	Generation int64                   `json:"generation"`
	Part       int                     `json:"part"`
	Version    string                  `json:"resource_version"`
	Complete   bool                    `json:"complete"`
	Pods       []provider.MonitoredPod `json:"pods"`
}

type Cursor struct {
	Generation int64 `json:"generation"`
	NextPart   int   `json:"next_part"`
}

type Query struct {
	Key
	After, Search, State, Node, UID, Owner, Sort string
	Limit                                        int
}

type Item struct {
	Usage *Usage `json:"usage,omitempty"`
	provider.MonitoredPod
	State string `json:"state"`
}

type Page struct {
	Scope Scope  `json:"scope"`
	Items []Item `json:"items"`
	Next  string `json:"next,omitempty"`
}

type ScopePage struct {
	NextCluster   string  `json:"next_cluster,omitempty"`
	NextNamespace string  `json:"next_namespace,omitempty"`
	Items         []Scope `json:"items"`
}

type Detail struct {
	Scope Scope `json:"scope"`
	Pod   Item  `json:"pod"`
}

func (b Batch) valid() bool {
	if b.Generation < 1 || b.Part < 0 || b.Part > provider.MaxMonitoredPods || !validVersion(b.Version) ||
		b.Pods == nil || len(b.Pods) > BatchSize || len(b.Pods) == 0 && !b.Complete {
		return false
	}
	uids, names := make(map[string]bool, len(b.Pods)), make(map[string]bool, len(b.Pods))
	for _, pod := range b.Pods {
		if !pod.Valid() || uids[pod.UID] || names[pod.Name] {
			return false
		}
		uids[pod.UID], names[pod.Name] = true, true
	}
	return true
}

func validVersion(value string) bool {
	return value != "0" && value != "" && len(value) <= 256 && !containsControl(value)
}
