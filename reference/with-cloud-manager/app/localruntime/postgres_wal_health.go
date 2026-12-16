package localruntime

import (
	"context"
	"errors"
	"sync"
	"time"

	"with-cloud-manager/app/delivery"
)

const postgresWALKind = "postgres-wal-archive"
const maxPostgresWALSources = 16
const postgresWALDefaultBacklog = 300
const postgresWALMaxBacklog = 24 * 60 * 60

type postgresWALSource struct {
	Name                 string `json:"name"`
	Profile              string `json:"profile"`
	PSQL                 string `json:"psql"`
	Socket               string `json:"socket_directory"`
	Port                 int    `json:"port,omitempty"`
	MaxBacklogAgeSeconds int    `json:"max_backlog_age_seconds,omitempty"`
}

type PostgresWALObservation struct {
	Status               string                      `json:"status"`
	Report               *delivery.PostgresWALHealth `json:"report,omitempty"`
	MaxBacklogAgeSeconds int                         `json:"max_backlog_age_seconds"`
}

func validPostgresWALSources(sources []postgresWALSource) bool {
	if len(sources) > maxPostgresWALSources {
		return false
	}
	names := make(map[string]struct{}, len(sources))
	profiles := make(map[string]struct{}, len(sources))
	for _, source := range sources {
		_, duplicateName := names[source.Name]
		_, duplicateProfile := profiles[source.Profile]
		if !protectionScheduleName.MatchString(source.Name) || !cleanAbsolute(source.Profile) ||
			!cleanAbsolute(source.PSQL) || !cleanAbsolute(source.Socket) || source.Port < 0 || source.Port > 65535 ||
			source.MaxBacklogAgeSeconds < 0 || source.MaxBacklogAgeSeconds > postgresWALMaxBacklog ||
			duplicateName || duplicateProfile {
			return false
		}
		names[source.Name] = struct{}{}
		profiles[source.Profile] = struct{}{}
	}
	return true
}

func collectPostgresWALHealth(ctx context.Context, sources []postgresWALSource) ([]Resource, error) {
	items := make([]Resource, len(sources))
	failures := make([]error, len(sources))
	var group sync.WaitGroup
	for i, source := range sources {
		group.Go(func() {
			port, backlog := source.Port, source.MaxBacklogAgeSeconds
			if port == 0 {
				port = 5432
			}
			if backlog == 0 {
				backlog = postgresWALDefaultBacklog
			}
			report, err := delivery.ReadPostgresWALHealth(ctx, source.Profile, source.PSQL, source.Socket, port, time.Duration(backlog)*time.Second)
			observation := PostgresWALObservation{Status: "observed", MaxBacklogAgeSeconds: backlog, Report: &report}
			if err != nil || !observation.valid() {
				observation.Status, observation.Report = "unavailable", nil
				failures[i] = errObservation
			}
			items[i] = Resource{ID: postgresWALKind + "/" + source.Name, Kind: postgresWALKind, Name: source.Name,
				State: observation.resourceState(), PostgresWAL: &observation}
		})
	}
	group.Wait()
	return items, errors.Join(failures...)
}

func (o PostgresWALObservation) resourceState() string {
	if o.Report == nil {
		return "unknown"
	}
	switch o.Report.State {
	case "healthy", "backlog":
		return "running"
	case "disabled":
		return "stopped"
	default:
		return "degraded"
	}
}

func (o PostgresWALObservation) valid() bool {
	if o.MaxBacklogAgeSeconds < 1 || o.MaxBacklogAgeSeconds > postgresWALMaxBacklog {
		return false
	}
	r := o.Report
	if r == nil {
		return o.Status == "unavailable"
	}
	if o.Status != "observed" || r.CheckedAt.IsZero() || r.PendingFiles < 0 || (r.PendingFiles > 0) != (r.OldestPending != nil) {
		return false
	}
	for _, when := range []*time.Time{r.LastArchivedAt, r.LastFailedAt, r.OldestPending} {
		if when != nil && (when.IsZero() || when.After(r.CheckedAt)) {
			return false
		}
	}
	if r.State == "disabled" {
		return true
	}
	failed := r.LastFailedAt != nil && (r.LastArchivedAt == nil || !r.LastFailedAt.Before(*r.LastArchivedAt))
	if failed {
		return r.State == "failed"
	}
	if r.OldestPending != nil && r.CheckedAt.Sub(*r.OldestPending) >= time.Duration(o.MaxBacklogAgeSeconds)*time.Second {
		return r.State == "lagging"
	}
	if r.LastArchivedAt == nil {
		return r.State == "awaiting_archive"
	}
	if r.State == "archive_unverified" {
		return true
	}
	return r.PendingFiles > 0 && r.State == "backlog" || r.PendingFiles == 0 && r.State == "healthy"
}

func validPostgresWALResource(item Resource) bool {
	o := item.PostgresWAL
	return o != nil && o.valid() && protectionScheduleName.MatchString(item.Name) &&
		item.ID == postgresWALKind+"/"+item.Name && item.State == o.resourceState() &&
		item.Parent == "" && item.Runtime == "" && item.Utilization == nil && item.CPU == 0 &&
		item.CPUMilli == 0 && item.MemoryBytes == 0 && item.DiskBytes == 0
}
