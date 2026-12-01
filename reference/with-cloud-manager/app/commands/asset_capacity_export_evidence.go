package commands

import (
	"net/http"
	"time"

	"with-cloud-manager/app/models"
)

type assetCapacityExportEvidence struct {
	Probes       []assetCapacityExportProbe   `json:"preflight"`
	Attempts     []assetCapacityExportAttempt `json:"attempts,omitempty"`
	ThresholdMet bool                         `json:"threshold_met"`
}

type assetCapacityExportProbe struct {
	Actor    string `json:"actor"`
	Format   string `json:"format"`
	Foreign  bool   `json:"foreign_credentials"`
	Status   int    `json:"status,omitempty"`
	Revision string `json:"api_revision,omitempty"`
}

type assetCapacityExportAttempt struct {
	Name              string    `json:"name"`
	StartedAt         time.Time `json:"started_at"`
	FinishedAt        time.Time `json:"finished_at"`
	Status            int       `json:"status,omitempty"`
	Revision          string    `json:"api_revision,omitempty"`
	Rows              int       `json:"rows,omitempty"`
	SHA256            string    `json:"sha256,omitempty"`
	Admission         string    `json:"admission,omitempty"`
	RetryAfterSeconds int       `json:"retry_after_seconds,omitempty"`
	Issue             string    `json:"issue,omitempty"`
}

func exportCapacityProbes() []assetCapacityExportProbe {
	probes := make([]assetCapacityExportProbe, 0, 8)
	for _, actor := range []string{exportPrimary, exportPeer} {
		for _, format := range []string{exportCSV, exportCMDB} {
			probes = append(probes, assetCapacityExportProbe{Actor: actor, Format: format},
				assetCapacityExportProbe{Actor: actor, Format: format, Foreign: true})
		}
	}
	return probes
}

func exportCapacityProbePassed(probe assetCapacityExportProbe, revision string) bool {
	expected := http.StatusOK
	if probe.Foreign {
		expected = http.StatusForbidden
	}
	return probe.Status == expected && probe.Revision == revision
}

func validCapacityExportEvidence(plan *assetCapacityExportManifest, evidence *assetCapacityExportEvidence,
	start, until time.Time, revision string,
) bool {
	if plan == nil {
		return evidence == nil
	}
	expected := exportCapacityProbes()
	if evidence == nil || revision == "" || len(evidence.Probes) != len(expected) || len(evidence.Attempts) != len(plan.Cases) {
		return false
	}
	for i, probe := range evidence.Probes {
		if probe.Actor != expected[i].Actor || probe.Format != expected[i].Format || probe.Foreign != expected[i].Foreign ||
			!exportCapacityProbePassed(probe, revision) {
			return false
		}
	}
	peerSucceeded := make(map[string][]assetCapacityExportAttempt, 2)
	peerThrottled := 0
	for i, attempt := range evidence.Attempts {
		sample := plan.Cases[i]
		at := start.Add(time.Duration(sample.OffsetMS) * time.Millisecond)
		if attempt.Name != sample.Name || attempt.Issue != "" || attempt.Revision != revision ||
			attempt.StartedAt.Before(at) || !attempt.FinishedAt.After(attempt.StartedAt) || attempt.FinishedAt.After(until) {
			return false
		}
		if sample.Actor == exportPeer && attempt.Status == http.StatusTooManyRequests {
			if attempt.Admission != models.AssetExportBusy || attempt.RetryAfterSeconds < 1 || attempt.RetryAfterSeconds > 65535 ||
				attempt.Rows != 0 || attempt.SHA256 != "" {
				return false
			}
			peerThrottled++
			continue
		}
		if attempt.Status != http.StatusOK || attempt.RetryAfterSeconds != 0 || attempt.Admission != "" ||
			attempt.Rows != plan.scope(sample.Actor).expectedRows(sample.Format) || !validReleaseHex(attempt.SHA256, 32) {
			return false
		}
		if sample.Actor == exportPeer {
			peerSucceeded[sample.Format] = append(peerSucceeded[sample.Format], attempt)
		}
	}
	if peerThrottled == 0 || len(peerSucceeded[exportCSV]) == 0 || len(peerSucceeded[exportCMDB]) == 0 {
		return false
	}
	for i, attempt := range evidence.Attempts {
		sample := plan.Cases[i]
		if (sample.Actor == exportPrimary || attempt.Status == http.StatusTooManyRequests) &&
			!overlapsExportPressure(attempt, peerSucceeded[sample.Format]) {
			return false
		}
	}
	return true
}

func overlapsExportPressure(attempt assetCapacityExportAttempt, peers []assetCapacityExportAttempt) bool {
	for _, peer := range peers {
		if attempt.StartedAt.Before(peer.FinishedAt) && peer.StartedAt.Before(attempt.FinishedAt) {
			return true
		}
	}
	return false
}

func (e *assetCapacityExportEvidence) verifiedResponses() int {
	if e == nil {
		return 0
	}
	count := 0
	for _, probe := range e.Probes {
		if probe.Status == http.StatusOK {
			count++
		}
	}
	for _, attempt := range e.Attempts {
		if attempt.Status == http.StatusOK {
			count++
		}
	}
	return count
}
