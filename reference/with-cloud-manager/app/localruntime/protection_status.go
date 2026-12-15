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
	Name string `json:"name"`
	File string `json:"file"`
}

type ProtectionObservation struct {
	Status  string                     `json:"status"`
	Receipt *delivery.ProtectionStatus `json:"receipt,omitempty"`
}

func validProtectionSources(sources []protectionStatusSource) bool {
	if len(sources) > maxProtectionStatuses {
		return false
	}
	seen := make(map[string]bool, len(sources))
	for _, source := range sources {
		if !protectionScheduleName.MatchString(source.Name) || !cleanAbsolute(source.File) ||
			filepath.Base(source.File) != source.Name+".json" || seen[source.Name] {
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
		receipt, err := delivery.ReadProtectionStatus(source.File)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil || receipt.Schedule != source.Name || receipt.Current.StartedAt.After(now.Add(30*time.Second)) ||
			receipt.Current.FinishedAt != nil && receipt.Current.FinishedAt.After(now.Add(30*time.Second)):
			observed.Status = "unreadable"
			failures = errors.Join(failures, errObservation, err)
		default:
			observed.Status = receipt.Current.State
			observed.Receipt = &receipt
			if !now.Before(receipt.NextDue.Add(protectionScheduleGrace)) {
				observed.Status = "overdue"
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
	if report.Receipt == nil {
		return report.Status == "waiting" || report.Status == "unreadable"
	}
	return report.Receipt.Valid() && report.Receipt.Schedule == item.Name &&
		(report.Status == "overdue" || report.Status == report.Receipt.Current.State)
}

func (r ProtectionObservation) resourceState() string {
	switch r.Status {
	case "complete", "running":
		return "running"
	case "capture_failed", "remote_failed", "overdue":
		return "degraded"
	default:
		return "unknown"
	}
}
