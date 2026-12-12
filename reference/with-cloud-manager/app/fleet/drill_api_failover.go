package fleet

import (
	"errors"
	"strings"
	"time"

	"with-cloud-manager/internal/provider/redfish"
)

func (r *DrillReport) checkAPIBackends(plan Plan, target string, baseline, during, after DrillSample) error {
	seen := make(map[string]bool, 3)
	var maxReadMS int64
	var previousFinished time.Time
	for _, sample := range []DrillSample{baseline, during, after} {
		probe := sample.APIProbe
		if probe == nil || probe.Endpoint != plan.Endpoint || !redfish.ValidUUID(probe.AuditID) ||
			probe.StartedAt.IsZero() || probe.StartedAt.Before(sample.Observation.At) ||
			!previousFinished.Before(sample.Observation.At) || !probe.FinishedAt.After(probe.StartedAt) ||
			!probe.inWindow(probe.AuditedAt) || !sample.witnessedAPIBackend(probe) {
			return errors.New("API failover requires an audited request on a healthy, approved Server for every phase")
		}
		id := strings.ToLower(probe.AuditID)
		if seen[id] {
			return errors.New("API failover phases cannot reuse an audit ID")
		}
		seen[id] = true
		previousFinished = probe.FinishedAt
		maxReadMS = max(maxReadMS, probe.FinishedAt.Sub(probe.StartedAt).Milliseconds())
	}
	if baseline.APIProbe.Backend != target || during.APIProbe.Backend == target {
		return errors.New("fixed API entrance did not witness a switch from the failed Server")
	}
	r.BaselineBackend, r.FailureBackend, r.RecoveredBackend = baseline.APIProbe.Backend, during.APIProbe.Backend, after.APIProbe.Backend
	r.MaxObservedAPIReadMS = maxReadMS
	r.ObservedRecoveryMS = previousFinished.Sub(during.Observation.At).Milliseconds()
	return nil
}

func (s DrillSample) witnessedAPIBackend(probe *DrillAPIProbe) bool {
	for _, node := range s.Observation.Nodes {
		if node.Name == probe.Backend {
			return node.Role == "server" && drillReady(node) && node.UID == probe.BackendUID
		}
	}
	return false
}
