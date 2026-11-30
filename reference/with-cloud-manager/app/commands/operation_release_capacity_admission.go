package commands

import (
	"math"
	"net/http"
	"net/url"
	"slices"
	"time"

	"with-cloud-manager/app/models"
)

func releaseAdmissionIDs(data []byte, base *url.URL, policy operationReleasePolicy,
	manifest operationAdmissionManifest,
) (map[[3]string][]string, bool) {
	window := policy.Capacity
	var report operationAdmissionReport
	maxP95 := 0
	for _, c := range manifest.Cases {
		maxP95 = max(maxP95, c.MaxP95MS)
	}
	plan := AssetArrivalPlan(manifest.DurationSeconds, manifest.Rate, manifest.Workers, time.Duration(maxP95)*time.Millisecond)
	if !models.DecodeUniqueJSONObject(data, &report, false) || !matchesCapacityBase(report.APIBase, base) || report.Version != 1 ||
		report.Tenant != policy.Tenant || report.Project != policy.Project || report.ManifestSHA256 != window.AdmissionWorkloadSHA256 ||
		!report.From.Equal(window.From) || !report.Until.Equal(window.Until) || report.FinishedAt.After(policy.Until) ||
		report.APIRevision != manifest.APIRevision || report.UnverifiedAPIResponses != 0 ||
		report.Interrupted || !report.ThresholdMet || report.Rate != manifest.Rate || report.Workers != manifest.Workers ||
		report.QueueLimit != plan.waiting || len(report.Samples) != len(manifest.Requests) {
		return nil, false
	}
	idsByCohort := make(map[[3]string][]string)
	for i, request := range manifest.Requests {
		sample := &report.Samples[i]
		at := window.From.Add(time.Duration(i) * time.Second / time.Duration(manifest.Rate))
		if sample.Index != i+1 || sample.Case != request.Case || sample.State != "accepted" || sample.HTTPStatus != http.StatusAccepted ||
			sample.SentAt == nil || sample.SentAt.Before(at) || !sample.SentAt.Before(window.Until) ||
			report.FinishedAt.Before(*sample.SentAt) || math.Abs(sample.QueueMS-durationMS(sample.SentAt.Sub(at))) > 0.001 ||
			sample.RTTMS <= 0 || sample.RTTMS > durationMS(time.Hour) || len(sample.OperationIDs) != len(request.Expected) ||
			(request.Command == "submit-batch" && !releaseIdentifier(sample.BatchID)) ||
			(request.Command != "submit-batch" && sample.BatchID != "") {
			return nil, false
		}
		sample.rtt = time.Duration(math.Round(sample.RTTMS * float64(time.Millisecond)))
		for j, id := range sample.OperationIDs {
			if !releaseIdentifier(id) {
				return nil, false
			}
			expected := request.Expected[j]
			key := capacityCohortKey(expected.Account, expected.Region, expected.Action)
			idsByCohort[key] = append(idsByCohort[key], id)
		}
	}
	saved := report.Cases
	report.Cases = nil
	report.summarize(manifest.Cases)
	return idsByCohort, report.ThresholdMet && slices.Equal(report.Cases, saved)
}
