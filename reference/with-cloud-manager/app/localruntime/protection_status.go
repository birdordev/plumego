package localruntime

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"with-cloud-manager/app/delivery"
)

const protectionScheduleKind = "protection-schedule"
const maxProtectionStatuses = 16
const protectionScheduleGrace = 15 * time.Minute

var protectionScheduleName = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,43}[a-z0-9])?$`)

type protectionStatusSource struct {
	RepositoryAudit bool      `json:"repository_audit,omitempty"`
	Name            string    `json:"name"`
	File            string    `json:"file"`
	ScheduleFile    string    `json:"schedule_file,omitempty"`
	ActiveAt        time.Time `json:"active_at,omitzero"`
}

type ProtectionObservation struct {
	Audit        *delivery.ProtectionAudit  `json:"audit,omitempty"`
	Status       string                     `json:"status"`
	Receipt      *delivery.ProtectionStatus `json:"receipt,omitempty"`
	ActiveAt     time.Time                  `json:"active_at,omitzero"`
	ExpectedSlot time.Time                  `json:"expected_slot,omitzero"`
	NextDue      time.Time                  `json:"next_due,omitzero"`
}

func validProtectionSources(sources []protectionStatusSource) bool {
	if len(sources) > maxProtectionStatuses {
		return false
	}
	seen := make(map[string]bool, len(sources))
	for _, source := range sources {
		if !protectionScheduleName.MatchString(source.Name) || !cleanAbsolute(source.File) ||
			filepath.Base(source.File) != source.Name+".json" || seen[source.Name] ||
			(source.ScheduleFile == "") != source.ActiveAt.IsZero() ||
			source.ScheduleFile != "" && (!cleanAbsolute(source.ScheduleFile) || source.ScheduleFile == source.File) {
			return false
		}
		seen[source.Name] = true
	}
	return true
}

func collectProtectionStatuses(sources []protectionStatusSource, now time.Time) ([]Resource, error) {
	items := make([]Resource, 0, len(sources))
	var failures error
	for _, source := range sources {
		observed := ProtectionObservation{Status: "waiting"}
		if source.RepositoryAudit {
			audit, err := delivery.ReadProtectionAudit(source.File, source.Name)
			if err != nil {
				failures = errors.Join(failures, errObservation, err)
				audit = delivery.ProtectionAudit{Schedule: source.Name, State: "failed", CheckedAt: now.UTC()}
			}
			observed.Audit = &audit
		}
		receipt, interrupted, err := delivery.ObserveProtectionStatus(source.File)
		switch {
		case errors.Is(err, os.ErrNotExist) && receipt.Version == 0:
		case err != nil || receipt.Schedule != source.Name || receipt.Current.StartedAt.After(now.Add(30*time.Second)) ||
			receipt.Current.FinishedAt != nil && receipt.Current.FinishedAt.After(now.Add(30*time.Second)):
			observed.Status = "unreadable"
			failures = errors.Join(failures, errObservation, err)
		default:
			observed.Status = receipt.Current.State
			if interrupted {
				observed.Status = "interrupted"
			}
			observed.Receipt = &receipt
		}
		if observed.NextDue.IsZero() && observed.Receipt != nil && !now.Before(receipt.NextDue.Add(protectionScheduleGrace)) {
			observed.Status = "overdue"
		}
		if source.ScheduleFile != "" {
			expected, next, err := delivery.ProtectionMonitoringWindow(source.ScheduleFile, source.Name, source.File, source.ActiveAt, now)
			if err != nil {
				failures = errors.Join(failures, errObservation, err)
			} else {
				observed.ActiveAt, observed.ExpectedSlot, observed.NextDue = source.ActiveAt.UTC(), expected, next
				if !expected.IsZero() && !now.Before(expected.Add(protectionScheduleGrace)) &&
					(observed.Receipt == nil || observed.Receipt.Current.Slot.Before(expected)) {
					observed.Status = "overdue"
				}
			}
		}
		items = append(items, Resource{ID: protectionScheduleKind + "/" + source.Name, Kind: protectionScheduleKind,
			Name: source.Name, State: observed.resourceState(), Protection: &observed})
	}
	return items, failures
}

func validProtectionResource(item Resource) bool {
	report := item.Protection
	if report == nil || !protectionScheduleName.MatchString(item.Name) || item.ID != protectionScheduleKind+"/"+item.Name ||
		item.Parent != "" || item.Runtime != "" || item.Utilization != nil || item.CPU != 0 || item.CPUMilli != 0 ||
		item.MemoryBytes != 0 || item.DiskBytes != 0 || item.State != report.resourceState() {
		return false
	}
	if report.Audit != nil && !report.Audit.ValidFor(item.Name) {
		return false
	}
	if report.ActiveAt.IsZero() != report.NextDue.IsZero() ||
		!report.NextDue.IsZero() && report.NextDue.Before(report.ActiveAt) ||
		!report.ExpectedSlot.IsZero() && (report.ExpectedSlot.Before(report.ActiveAt) || !report.NextDue.After(report.ExpectedSlot)) {
		return false
	}
	if report.Receipt == nil {
		return report.Status == "waiting" || report.Status == "unreadable" ||
			report.Status == "overdue" && !report.ExpectedSlot.IsZero()
	}
	return report.Receipt.Valid() && report.Receipt.Schedule == item.Name &&
		(report.Status == "overdue" || report.Status == report.Receipt.Current.State ||
			report.Status == "interrupted" && report.Receipt.Current.State == "running")
}

func (r ProtectionObservation) resourceState() string {
	switch r.Status {
	case "complete", "running":
		return "running"
	case "capture_failed", "remote_failed", "interrupted", "overdue":
		return "degraded"
	default:
		return "unknown"
	}
}
