package localruntime

import (
	"errors"
	"regexp"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/provider"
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
	Kiri                *KiriObservation             `json:"kiri,omitempty"`
	MySQLInventory      *MySQLInventory              `json:"mysql_inventory,omitempty"`
	PostgresInventory   *PostgresInventory           `json:"postgres_inventory,omitempty"`
	PostgresWAL         *PostgresWALObservation      `json:"postgres_wal,omitempty"`
	Protection          *ProtectionObservation       `json:"protection,omitempty"`
	MySQLArchive        *MySQLArchiveObservation     `json:"mysql_binlog,omitempty"`
	Registry            *RegistryObservation         `json:"registry,omitempty"`
	Host                *HostDetails                 `json:"host,omitempty"`
	Fleet               *FleetSample                 `json:"fleet,omitempty"`
	Utilization         *Utilization                 `json:"utilization,omitempty"`
	Project             *delivery.ProjectObservation `json:"project,omitempty"`
	ID                  string                       `json:"id"`
	Parent              string                       `json:"parent,omitempty"`
	Kind                string                       `json:"kind"`
	Name                string                       `json:"name"`
	State               string                       `json:"state"`
	Runtime             string                       `json:"runtime,omitempty"`
	ComposeEngineSHA256 string                       `json:"compose_engine_sha256,omitempty"`
	CPUMilli            int64                        `json:"cpu_milli,omitempty"`
	CPU                 int64                        `json:"cpu,omitempty"`
	MemoryBytes         int64                        `json:"memory_bytes,omitempty"`
	DiskBytes           int64                        `json:"disk_bytes,omitempty"`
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
	fleets := make(map[string]struct{})
	registryCount, protectionCount, mysqlArchiveCount, postgresWALCount, postgresInventoryCount, mysqlInventoryCount := 0, 0, 0, 0, 0, 0
	for _, item := range resources {
		if !item.valid() {
			return false
		}
		if item.Kind == FleetKind {
			fleets[item.ID] = struct{}{}
		}
		if item.Kind == registryProfileKind {
			registryCount++
			if registryCount > maxRegistryProfiles {
				return false
			}
		}
		if item.Kind == protectionScheduleKind {
			protectionCount++
			if protectionCount > maxProtectionStatuses {
				return false
			}
		}
		if item.Kind == mysqlInventoryKind {
			mysqlInventoryCount++
			if mysqlInventoryCount > maxMySQLInstances {
				return false
			}
		}
		if item.Kind == mysqlArchiveKind {
			mysqlArchiveCount++
			if mysqlArchiveCount > maxMySQLArchiveSources {
				return false
			}
		}
		if item.Kind == postgresWALKind {
			postgresWALCount++
			if postgresWALCount > maxPostgresWALSources {
				return false
			}
		}
		if item.Kind == postgresInventoryKind {
			postgresInventoryCount++
			if postgresInventoryCount > maxPostgresInventorySources {
				return false
			}
		}
		if _, exists := parents[item.ID]; exists {
			return false
		}
		parents[item.ID] = item.Parent
	}
	for _, item := range resources {
		if item.Kind == FleetNodeKind {
			if _, ok := fleets[item.Parent]; !ok {
				return false
			}
		}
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
	if item.Kiri != nil && (item.Kind != "docker-engine" || item.Runtime != "docker" || !item.Kiri.valid()) {
		return false
	}
	nameOK := validLabel.MatchString(item.Name)
	runtimeOK := item.Runtime == "" || validLabel.MatchString(item.Runtime)
	switch item.Kind {
	case protectionScheduleKind:
		if !validProtectionResource(item) {
			return false
		}
	case postgresInventoryKind:
		if !validPostgresInventoryResource(item) {
			return false
		}
	case postgresWALKind:
		if !validPostgresWALResource(item) {
			return false
		}
	case mysqlInventoryKind:
		if !validMySQLInventoryResource(item) {
			return false
		}
	case mysqlArchiveKind:
		if !validMySQLArchiveResource(item) {
			return false
		}
	case registryProfileKind:
		if !validRegistryObservation(item) {
			return false
		}
	case nativeProjectKind:
		if !validProjectResource(item) {
			return false
		}
	case FleetKind, FleetNodeKind:
		if item.Fleet == nil || !item.Fleet.valid(item.Kind) || (item.Kind == FleetKind && item.Parent != "") {
			return false
		}
		runtimeOK = runtimeOK || item.Kind == FleetKind && provider.ValidKubernetesGitVersion(item.Runtime)
	case "colima-profile", "lima-vm", "linux-host", "docker-engine", "docker-image", "docker-network", "docker-volume", "compose-project", "compose-service", "container", "network", "volume", "podman-engine", "podman-image", "podman-network", "podman-volume":
	case "kubernetes-cluster", "kubernetes-node":
		nameOK = provider.ValidWorkloadName(item.Name)
		runtimeOK = item.Runtime == "" || provider.ValidKubernetesGitVersion(item.Runtime)
	case "kubernetes-namespace", "kubernetes-workload":
		nameOK = provider.ValidWorkloadName(item.Name)
	default:
		return false
	}
	if item.Host != nil && (item.Kind != "linux-host" || item.Utilization == nil || !item.Host.valid() ||
		!validHostServiceControls(item.Host.ServiceControls, item.ID)) {
		return false
	}
	if item.Host != nil && item.Host.Processes != nil {
		for _, process := range item.Host.Processes.Items {
			if process.Termination != nil && process.Termination.Resource != item.ID {
				return false
			}
		}
	}
	if item.Host != nil && item.Host.Storage != nil {
		for _, group := range item.Host.Storage.VolumeGroups {
			for _, restore := range group.CrossPoolRestores {
				if restore.Plan != nil && restore.Plan.Resource != item.ID {
					return false
				}
			}
			for _, snapshot := range group.SnapshotRetention {
				if snapshot.Plan != nil && snapshot.Plan.Resource != item.ID {
					return false
				}
			}
			for _, snapshot := range group.ThinSnapshots {
				if snapshot.Plan != nil && snapshot.Plan.Resource != item.ID {
					return false
				}
			}
			for _, pool := range group.ThinPools {
				if pool.Plan != nil && pool.Plan.Resource != item.ID {
					return false
				}
			}
			for _, volume := range group.ThinVolumes {
				if volume.Plan != nil && volume.Plan.Resource != item.ID {
					return false
				}
			}
			if group.Plan != nil && group.Plan.Resource != item.ID {
				return false
			}
		}
		for _, mount := range item.Host.Storage.Mounts {
			if mount.Plan != nil && mount.Plan.Resource != item.ID ||
				mount.BootPlan != nil && mount.BootPlan.Resource != item.ID ||
				mount.GrowthPlan != nil && mount.GrowthPlan.Resource != item.ID ||
				mount.MembershipPlan != nil && mount.MembershipPlan.Resource != item.ID {
				return false
			}
		}
	}
	if item.Fleet != nil && item.Kind != FleetKind && item.Kind != FleetNodeKind {
		return false
	}
	if item.Project != nil && item.Kind != nativeProjectKind {
		return false
	}
	if item.ComposeEngineSHA256 != "" && (item.Kind != "compose-project" ||
		(item.Runtime != "docker" && item.Runtime != "podman") || !validSHA(item.ComposeEngineSHA256)) {
		return false
	}
	if item.Registry != nil && item.Kind != registryProfileKind || item.Protection != nil && item.Kind != protectionScheduleKind {
		return false
	}
	if item.PostgresInventory != nil && item.Kind != postgresInventoryKind || item.MySQLInventory != nil && item.Kind != mysqlInventoryKind {
		return false
	}
	if item.MySQLArchive != nil && item.Kind != mysqlArchiveKind || item.PostgresWAL != nil && item.Kind != postgresWALKind {
		return false
	}
	switch item.State {
	case "running", "stopped", "degraded", "unknown":
	default:
		return false
	}
	return (item.Utilization == nil || item.Utilization.ValidFor(item.Kind)) && validAssetID.MatchString(item.ID) && nameOK &&
		runtimeOK &&
		item.CPU >= 0 && item.CPUMilli >= 0 && (item.CPU == 0 || item.CPUMilli == 0) && item.MemoryBytes >= 0 && item.DiskBytes >= 0
}
