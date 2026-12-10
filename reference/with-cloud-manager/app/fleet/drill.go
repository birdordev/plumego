package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/localruntime"
)

type DrillSample struct {
	PlanSHA     string                  `json:"plan_sha256"`
	ClusterUID  string                  `json:"cluster_uid"`
	Observation FleetObservation        `json:"observation"`
	Connector   *localruntime.Connector `json:"connector,omitempty"`
}

type DrillReport struct {
	Scenario             string `json:"scenario"`
	Target               string `json:"target,omitempty"`
	Nodes                int    `json:"nodes"`
	ClusterUID           string `json:"cluster_uid"`
	ObservedRecoveryMS   int64  `json:"observed_recovery_ms"`
	MaxObservedAPIReadMS int64  `json:"max_observed_api_read_ms"`
	Passed               bool   `json:"passed"`
}

func (s Station) CaptureDrill(ctx context.Context, c Cloud, connector string) (DrillSample, error) {
	o := s.Observe(ctx)
	sample := DrillSample{PlanSHA: s.Plan.digest(), Observation: o}
	for _, server := range s.Plan.Nodes[:3] {
		read, cancel := context.WithTimeout(ctx, 6*time.Second)
		uid, err := s.kubeUIDAt(read, server, "namespace", "", "kube-system")
		cancel()
		if err == nil {
			sample.ClusterUID = uid
			break
		}
	}
	if sample.ClusterUID == "" {
		return sample, errors.New("cannot verify cluster identity during drill")
	}
	if connector != "" {
		if !labelPattern.MatchString(connector) {
			return sample, errors.New("invalid drill connector name")
		}
		var status localruntime.Connector
		if err := c.request(ctx, projecthttp.Request{Target: c.project.JoinPath("local-connectors", connector), Method: http.MethodGet, Status: http.StatusOK}, nil, &status); err != nil {
			return sample, err
		}
		if status.ID != connector {
			return sample, errors.New("unexpected connector identity")
		}
		sample.Connector = &status
	}
	return sample, ctx.Err()
}

func CheckDrill(p Plan, scenario, target string, maxRecovery time.Duration, maxAPIReadMS int64, require20 bool,
	baseline, during, after DrillSample) (DrillReport, error) {
	out := DrillReport{Scenario: scenario, Target: target, Nodes: len(p.Nodes), ClusterUID: baseline.ClusterUID}
	if maxRecovery <= 0 || maxAPIReadMS <= 0 || (require20 && len(p.Nodes) != 20) ||
		!labelPattern.MatchString(baseline.ClusterUID) || !baseline.Observation.At.Before(during.Observation.At) ||
		!during.Observation.At.Before(after.Observation.At) {
		return out, errors.New("invalid drill limits, size or observation order")
	}
	beforeState, issueState, afterState := map[string]NodeObservation{}, map[string]NodeObservation{}, map[string]NodeObservation{}
	for i, sample := range []DrillSample{baseline, during, after} {
		if sample.PlanSHA != p.digest() || sample.ClusterUID != baseline.ClusterUID || sample.Observation.Site != p.Site ||
			!sample.Observation.APIReady || len(sample.Observation.Nodes) != len(p.Nodes) ||
			sample.Observation.APILatencyMS < 0 {
			return out, errors.New("fleet identity or fixed API endpoint was not confirmed")
		}
		out.MaxObservedAPIReadMS = max(out.MaxObservedAPIReadMS, sample.Observation.APILatencyMS)
		states := []map[string]NodeObservation{beforeState, issueState, afterState}[i]
		for index, expected := range p.Nodes {
			n := sample.Observation.Nodes[index]
			if n.Name != expected.Name || n.Role != expected.Role {
				return out, errors.New("drill observation does not match approved fleet")
			}
			states[n.Name] = n
		}
	}
	out.ObservedRecoveryMS = after.Observation.At.Sub(during.Observation.At).Milliseconds()
	if out.ObservedRecoveryMS > maxRecovery.Milliseconds() || out.MaxObservedAPIReadMS > maxAPIReadMS {
		return out, errors.New("drill exceeded the approved latency or recovery limit")
	}
	for _, n := range p.Nodes {
		before, observed, recovered := beforeState[n.Name], issueState[n.Name], afterState[n.Name]
		if !drillReady(before) || !drillReady(recovered) || before.UID != recovered.UID {
			return out, errors.New("drill baseline and recovery require the same healthy node identities")
		}
		if n.Name != target && (!drillReady(observed) || before.UID != observed.UID) {
			return out, errors.New("unrelated node degraded during drill")
		}
	}
	switch scenario {
	case "server-loss", "agent-loss":
		current, exists := issueState[target]
		want := "server"
		if scenario == "agent-loss" {
			want = "agent"
		}
		if !exists || current.Role != want || (current.Condition != "not_ready" && current.Condition != "unknown") ||
			(current.UID != "" && current.UID != beforeState[target].UID) ||
			(want == "server" && current.EtcdReady != nil && *current.EtcdReady) {
			return out, errors.New("requested node loss was not witnessed")
		}
	case "connector-loss":
		base, down, up := baseline.Connector, during.Connector, after.Connector
		if target != "" || base == nil || down == nil || up == nil || base.ID == "" || base.ID != down.ID || base.ID != up.ID ||
			base.Agent != down.Agent || base.Agent != up.Agent || base.Status != "online" || down.Status != "offline" || up.Status != "online" ||
			base.ObservedAt == nil || down.ObservedAt == nil || up.ObservedAt == nil || !base.ObservedAt.Equal(*down.ObservedAt) ||
			!up.ObservedAt.After(*down.ObservedAt) || up.Sequence <= down.Sequence {
			return out, errors.New("connector outage, retained snapshot and recovery were not all witnessed")
		}
	default:
		return out, errors.New("unsupported drill scenario")
	}
	out.Passed = true
	return out, nil
}

func drillReady(n NodeObservation) bool {
	return n.UID != "" && n.Condition == "ready" && (n.Role != "server" || (n.EtcdReady != nil && *n.EtcdReady))
}

func ReadDrillSample(data []byte) (DrillSample, error) {
	var sample DrillSample
	err := json.Unmarshal(data, &sample)
	return sample, err
}
