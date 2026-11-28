package commands

import (
	"net/url"
	"reflect"
	"time"

	"with-cloud-manager/internal/inventory"
)

func validReleaseAssetWorkload(assets AssetCapacityManifest, window releaseCapacityPolicy) bool {
	return assets.Inventory != nil && assets.Operations != nil && assets.Operations.StartAt.Equal(window.From) &&
		window.Until.Equal(window.From.Add(time.Duration(assets.DurationSeconds)*time.Second))
}

func releaseAssetReport(data []byte, base, project *url.URL, policy operationReleasePolicy,
	assets AssetCapacityManifest,
) (assetCapacityOperationsEvidence, bool) {
	window := policy.Capacity
	var report AssetCapacityEvidence
	plan := AssetArrivalPlan(assets.DurationSeconds, assets.Rate, assets.Workers, time.Duration(assets.MaxP95MS)*time.Millisecond)
	if !decodeUniqueObject(data, &report, false) || !matchesCapacityBase(report.APIBase, base) || report.Tenant != policy.Tenant ||
		report.Project != policy.Project || report.ManifestSHA256 != window.AssetWorkloadSHA256 || report.StartedAt == nil ||
		!report.StartedAt.Equal(window.From) || report.FinishedAt.After(policy.Until) || !report.ThresholdMet ||
		report.Rate != assets.Rate || report.DurationSeconds != assets.DurationSeconds || report.Workers != assets.Workers ||
		report.MaxP95MS != assets.MaxP95MS || report.QueueLimit != plan.waiting || len(report.Cases) != len(assets.Cases) {
		return assetCapacityOperationsEvidence{}, false
	}
	for i, sample := range report.Cases {
		expected := (plan.Requests + len(assets.Cases) - 1 - i) / len(assets.Cases)
		if sample.Name != assets.Cases[i].Name || sample.Scheduled != expected || sample.Succeeded != expected ||
			sample.Failed != 0 || sample.Dropped != 0 || sample.PreflightError != "" || sample.FirstFailure != "" ||
			sample.P95MS <= 0 || sample.P95MS > float64(assets.MaxP95MS) {
			return assetCapacityOperationsEvidence{}, false
		}
	}
	monitor, err := prepareCapacityInventory(assets.Inventory, project, policy.Tenant, policy.Project, "", nil)
	if err != nil || !releaseInventoryReport(report.Inventory, monitor, *window, report.FinishedAt) {
		return assetCapacityOperationsEvidence{}, false
	}
	saved := report.Operations
	if saved == nil || !saved.From.Equal(window.From) || !saved.Until.Equal(window.Until) || saved.Issue != "" || !saved.ThresholdMet ||
		!saved.SettledAfter.Equal(window.Until.Add(time.Duration(assets.Operations.SettleSeconds)*time.Second)) ||
		report.FinishedAt.Before(saved.SettledAfter) || len(saved.Cases) != len(assets.Operations.Cases) {
		return assetCapacityOperationsEvidence{}, false
	}
	vendors := make(map[string]bool, len(monitor.probes))
	for _, probe := range monitor.probes {
		vendors[probe.scope.Provider] = true
	}
	for i, entry := range saved.Cases {
		if !reflect.DeepEqual(entry.Case, assets.Operations.Cases[i]) || !vendors[entry.Case.Provider] ||
			entry.AsOf == nil || entry.AsOf.Before(saved.SettledAfter) || entry.AsOf.After(policy.Until) ||
			!entry.Passed || entry.RequestError != "" || len(entry.Issues) != 0 || entry.Observed == nil ||
			!validLatencyTotals(*entry.Observed) || len(latencyGateIssues(entry.Case, *entry.Observed)) != 0 {
			return assetCapacityOperationsEvidence{}, false
		}
	}
	return *saved, true
}

func releaseInventoryReport(evidence *assetCapacityInventoryEvidence, monitor *assetCapacityInventoryMonitor,
	window releaseCapacityPolicy, finished time.Time,
) bool {
	if evidence == nil || !evidence.ThresholdMet || evidence.IntervalSeconds != monitor.evidence.IntervalSeconds ||
		evidence.MinimumFreshPercent != inventorySamplePercent || len(evidence.Rounds) < 3 ||
		(evidence.RepeatThresholdMet == nil) != (monitor.evidence.RepeatThresholdMet == nil) ||
		(evidence.RepeatThresholdMet != nil && !*evidence.RepeatThresholdMet) {
		return false
	}
	var previous time.Time
	asOf := make([]time.Time, len(monitor.probes))
	withinWindow := false
	for i, round := range evidence.Rounds {
		if !round.Passed || len(round.Providers) != len(monitor.probes) || round.StartedAt.IsZero() ||
			round.StartedAt.Before(previous) || round.FinishedAt.Before(round.StartedAt) || round.FinishedAt.After(finished) {
			return false
		}
		switch i {
		case 0:
			if round.Phase != "before" || round.FinishedAt.After(window.From) {
				return false
			}
		case len(evidence.Rounds) - 1:
			if round.Phase != "after" || round.StartedAt.Before(window.Until) {
				return false
			}
		default:
			if round.Phase != "during" || round.StartedAt.Before(window.From) {
				return false
			}
			withinWindow = withinWindow || round.StartedAt.Before(window.Until)
		}
		for j, observation := range round.Providers {
			probe := monitor.probes[j]
			sample := observation.Sample
			if sample == nil || observation.Failure != "" || observation.Provider != probe.scope.Provider ||
				sample.Type != "sample" || sample.inventorySampleScope != probe.scope || sample.Number != i+1 ||
				!sample.Passed || sample.Window != inventory.DefaultFreshnessWindow || !sample.AsOf.After(asOf[j]) ||
				sample.ExpectedScopes != probe.options.expected || sample.Summary.Total != probe.options.expected ||
				sample.ExpectedFingerprint != probe.options.fingerprint || sample.ScopeFingerprint != probe.options.fingerprint ||
				!validSampleCounts(sample.Summary, sample.Dispatch) || sample.Summary.Fresh < (sample.ExpectedScopes*inventorySamplePercent+99)/100 {
				return false
			}
			if since := probe.options.repeatSince; !since.IsZero() &&
				(!validInventoryRepeatSummary(sample.RepeatSummary, since, sample.AsOf, sample.Summary.Total) ||
					(round.Phase == "after" && (sample.AsOf.Before(window.Until) || !sample.completesRepeat()))) {
				return false
			}
			asOf[j] = sample.AsOf
		}
		previous = round.FinishedAt
	}
	return withinWindow
}
