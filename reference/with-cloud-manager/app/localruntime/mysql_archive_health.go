package localruntime

import (
	"errors"
	"os"
	"time"

	"with-cloud-manager/app/delivery"
)

const mysqlArchiveKind = "mysql-binlog-archive"
const maxMySQLArchiveSources = 16
const mysqlArchiveDefaultThreshold = 300
const mysqlArchiveMaxThreshold = 24 * 60 * 60

type mysqlArchiveSource struct {
	Name                 string `json:"name"`
	Profile              string `json:"profile"`
	StatusDirectory      string `json:"status_directory"`
	MaxStatusAgeSeconds  int    `json:"max_status_age_seconds,omitempty"`
	MaxBacklogAgeSeconds int    `json:"max_backlog_age_seconds,omitempty"`
}

type MySQLArchiveObservation struct {
	Status               string                       `json:"status"`
	Report               *delivery.MySQLArchiveHealth `json:"report,omitempty"`
	MaxStatusAgeSeconds  int                          `json:"max_status_age_seconds"`
	MaxBacklogAgeSeconds int                          `json:"max_backlog_age_seconds"`
}

func validMySQLArchiveSources(sources []mysqlArchiveSource) bool {
	if len(sources) > maxMySQLArchiveSources {
		return false
	}
	names := make(map[string]bool, len(sources))
	directories := make(map[string]bool, len(sources))
	for _, source := range sources {
		if !protectionScheduleName.MatchString(source.Name) || !cleanAbsolute(source.Profile) ||
			!cleanAbsolute(source.StatusDirectory) || source.Profile == source.StatusDirectory ||
			source.MaxStatusAgeSeconds < 0 || source.MaxStatusAgeSeconds > mysqlArchiveMaxThreshold ||
			source.MaxBacklogAgeSeconds < 0 || source.MaxBacklogAgeSeconds > mysqlArchiveMaxThreshold ||
			names[source.Name] || directories[source.StatusDirectory] {
			return false
		}
		names[source.Name], directories[source.StatusDirectory] = true, true
	}
	return true
}

func collectMySQLArchiveHealth(sources []mysqlArchiveSource, now time.Time) ([]Resource, error) {
	items := make([]Resource, 0, len(sources))
	var failures error
	for _, source := range sources {
		observed := MySQLArchiveObservation{
			Status: "missing", MaxStatusAgeSeconds: source.MaxStatusAgeSeconds, MaxBacklogAgeSeconds: source.MaxBacklogAgeSeconds,
		}
		if observed.MaxStatusAgeSeconds == 0 {
			observed.MaxStatusAgeSeconds = mysqlArchiveDefaultThreshold
		}
		if observed.MaxBacklogAgeSeconds == 0 {
			observed.MaxBacklogAgeSeconds = mysqlArchiveDefaultThreshold
		}
		report, err := delivery.ReadMySQLArchiveHealth(source.Profile, source.StatusDirectory, now,
			time.Duration(observed.MaxStatusAgeSeconds)*time.Second, time.Duration(observed.MaxBacklogAgeSeconds)*time.Second)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil || !report.Valid():
			observed.Status = "unreadable"
			failures = errors.Join(failures, errObservation, err)
		default:
			observed.Status = "observed"
			observed.Report = &report
		}
		items = append(items, Resource{ID: mysqlArchiveKind + "/" + source.Name, Kind: mysqlArchiveKind,
			Name: source.Name, State: observed.resourceState(), MySQLArchive: &observed})
	}
	return items, failures
}

func (r MySQLArchiveObservation) resourceState() string {
	if r.Report == nil {
		return "unknown"
	}
	if r.Report.Health == "healthy" {
		return "running"
	}
	return "degraded"
}

func validMySQLArchiveResource(item Resource) bool {
	r := item.MySQLArchive
	if r == nil || !protectionScheduleName.MatchString(item.Name) || item.ID != mysqlArchiveKind+"/"+item.Name ||
		item.Parent != "" || item.Runtime != "" || item.Utilization != nil || item.CPU != 0 || item.CPUMilli != 0 ||
		item.MemoryBytes != 0 || item.DiskBytes != 0 || item.State != r.resourceState() ||
		r.MaxStatusAgeSeconds < 1 || r.MaxStatusAgeSeconds > mysqlArchiveMaxThreshold ||
		r.MaxBacklogAgeSeconds < 1 || r.MaxBacklogAgeSeconds > mysqlArchiveMaxThreshold {
		return false
	}
	if r.Report == nil {
		return r.Status == "missing" || r.Status == "unreadable"
	}
	return r.Status == "observed" && r.Report.Valid()
}
