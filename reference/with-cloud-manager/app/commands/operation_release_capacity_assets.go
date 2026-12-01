package commands

import (
	"net/url"
	"reflect"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
)

func validReleaseAssetWorkload(assets AssetCapacityManifest, window releaseCapacityPolicy) bool {
	return assets.Inventory != nil && assets.Operations != nil && assets.Operations.StartAt.Equal(window.From) &&
		(!window.RequireInventoryContinuity || (assets.Inventory.RepeatSince != nil && !assets.Inventory.RepeatSince.IsZero())) &&
		(!window.RequireExportPressure || assets.ExportPressure != nil) &&
		window.Until.Equal(window.From.Add(time.Duration(assets.DurationSeconds)*time.Second))
}

func releaseAssetReport(data []byte, base *url.URL, policy operationReleasePolicy,
	assets AssetCapacityManifest, monitor *assetCapacityInventoryMonitor,
) (AssetCapacityEvidence, bool) {
	window := policy.Capacity
	var report AssetCapacityEvidence
	plan := AssetArrivalPlan(assets.DurationSeconds, assets.Rate, assets.Workers, time.Duration(assets.MaxP95MS)*time.Millisecond)
	if !models.DecodeUniqueJSONObject(data, &report, false) || !matchesCapacityBase(report.APIBase, base) || report.Tenant != policy.Tenant ||
		report.Project != policy.Project || report.ManifestSHA256 != window.AssetWorkloadSHA256 || report.StartedAt == nil ||
		!report.StartedAt.Equal(window.From) || report.FinishedAt.After(policy.Until) || !report.ThresholdMet ||
		report.Rate != assets.Rate || report.DurationSeconds != assets.DurationSeconds || report.Workers != assets.Workers ||
		report.MaxP95MS != assets.MaxP95MS || report.QueueLimit != plan.waiting || len(report.Cases) != len(assets.Cases) {
		return AssetCapacityEvidence{}, false
	}
	for i, sample := range report.Cases {
		expected := (plan.Requests + len(assets.Cases) - 1 - i) / len(assets.Cases)
		if sample.Name != assets.Cases[i].Name || sample.Scheduled != expected || sample.Succeeded != expected ||
			sample.Failed != 0 || sample.Dropped != 0 || sample.PreflightError != "" || sample.FirstFailure != "" ||
			sample.P95MS <= 0 || sample.P95MS > float64(assets.MaxP95MS) {
			return AssetCapacityEvidence{}, false
		}
	}
	if !releaseInventoryReport(report.Inventory, monitor, *window, report.FinishedAt) {
		return AssetCapacityEvidence{}, false
	}
	saved := report.Operations
	if saved == nil || !saved.From.Equal(window.From) || !saved.Until.Equal(window.Until) || saved.Issue != "" || !saved.ThresholdMet ||
		!saved.SettledAfter.Equal(window.Until.Add(time.Duration(assets.Operations.SettleSeconds)*time.Second)) ||
		report.FinishedAt.Before(saved.SettledAfter) || len(saved.Cases) != len(assets.Operations.Cases) {
		return AssetCapacityEvidence{}, false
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
			return AssetCapacityEvidence{}, false
		}
	}
	if (report.ExportPressure != nil && !report.ExportPressure.ThresholdMet) ||
		!validCapacityExportEvidence(assets.ExportPressure, report.ExportPressure, window.From, window.Until, assets.APIRevision) ||
		!validReleaseAssetAPIRevision(report, assets.APIRevision, plan.Requests) {
		return AssetCapacityEvidence{}, false
	}
	return report, true
}

func validReleaseAssetAPIRevision(report AssetCapacityEvidence, revision string, requests int) bool {
	evidence := report.APIRevisionEvidence
	if revision == "" {
		return evidence == nil
	}
	minimum := len(report.Cases) + requests + len(report.Operations.Cases) + report.ExportPressure.verifiedResponses()
	for _, round := range report.Inventory.Rounds {
		minimum += len(round.Providers)
	}
	// 操作分组最多各补读一次，采样器也可能丢弃收尾竞争中多发出的一轮请求。
	maximum := minimum + len(report.Operations.Cases) + len(report.Inventory.Rounds[0].Providers)
	return evidence != nil && evidence.Revision == revision && evidence.Unverified == 0 &&
		evidence.Matched >= int64(minimum) && evidence.Matched <= int64(maximum)
}

func releaseInventoryReport(evidence *assetCapacityInventoryEvidence, monitor *assetCapacityInventoryMonitor,
	window releaseCapacityPolicy, finished time.Time,
) bool {
	if evidence == nil || !evidence.ThresholdMet || evidence.IntervalSeconds != monitor.evidence.IntervalSeconds ||
		evidence.MinimumFreshPercent != inventorySamplePercent ||
		(evidence.RepeatThresholdMet == nil) != (monitor.evidence.RepeatThresholdMet == nil) ||
		(evidence.RepeatThresholdMet != nil && !*evidence.RepeatThresholdMet) ||
		!inventoryCapacityTimeline(evidence.Rounds, window.From, window.Until, finished) {
		return false
	}
	asOf := make([]time.Time, len(monitor.probes))
	bindings := make([]string, len(monitor.probes))
	for i, round := range evidence.Rounds {
		if len(round.Providers) != len(monitor.probes) {
			return false
		}
		for j, observation := range round.Providers {
			probe := monitor.probes[j]
			sample := observation.Sample
			if observation.Failure != "" || observation.Provider != probe.scope.Provider ||
				sample.Type != "sample" || sample.inventorySampleScope != probe.scope || sample.Number != i+1 ||
				!sample.Passed || sample.Window != inventory.DefaultFreshnessWindow || !sample.AsOf.After(asOf[j]) ||
				sample.ExpectedScopes != probe.options.expected || sample.Summary.Total != probe.options.expected ||
				sample.ExpectedFingerprint != probe.options.fingerprint || sample.ScopeFingerprint != probe.options.fingerprint ||
				!validSampleCounts(sample.Summary, sample.Dispatch) || sample.Summary.Fresh < (sample.ExpectedScopes*inventorySamplePercent+99)/100 {
				return false
			}
			if since := probe.options.repeatSince; !since.IsZero() &&
				(!validInventoryRepeatSummary(sample.RepeatSummary, since, sample.AsOf, sample.Summary.Total) ||
					(round.Phase == "after" && !sample.completesRepeat())) {
				return false
			}
			if window.RequireInventoryContinuity {
				if !inventory.ValidFreshnessScopeBindingFingerprint(sample.ScopeBindingFingerprint) ||
					(i > 0 && sample.ScopeBindingFingerprint != bindings[j]) {
					return false
				}
				bindings[j] = sample.ScopeBindingFingerprint
			}
			asOf[j] = sample.AsOf
		}
	}
	return true
}
