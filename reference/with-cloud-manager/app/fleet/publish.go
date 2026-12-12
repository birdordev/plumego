package fleet

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/internal/inventory"
)

func (s Station) PublishObservation(ctx context.Context, address, tokenPath, id string) (localruntime.Connector, error) {
	var saved localruntime.Connector
	if !labelPattern.MatchString(id) || (s.Plan.Enrollment != nil && s.Plan.Enrollment.Connector == id) {
		return saved, errors.New("dedicated fleet observation connector required")
	}
	token, err := privateFile(tokenPath, 4096)
	if err != nil {
		return saved, err
	}
	cloud, err := NewCloud(s.Plan, address, strings.TrimSpace(string(token)), nil)
	if err != nil {
		return saved, err
	}
	collection := cloud.project.JoinPath("local-connectors", id)
	observation := collection.JoinPath("observation")
	var binding localruntime.Connector
	if err := cloud.request(ctx, projecthttp.Request{Target: observation, Method: http.MethodGet, Status: http.StatusOK}, nil, &binding); err != nil {
		return saved, err
	}
	var prior localruntime.Snapshot
	if err := cloud.request(ctx, projecthttp.Request{Target: collection, Method: http.MethodGet, Status: http.StatusOK}, nil, &prior); err != nil {
		return saved, err
	}
	if binding.ID != id || prior.ID != id || binding.Agent != prior.Agent || prior.Status == "revoked" {
		return saved, errors.New("fleet observation connector identity mismatch")
	}
	previous, err := s.fleetPrevious(prior)
	if err != nil {
		return saved, err
	}
	now := s.Observe(ctx)
	if ctx.Err() != nil {
		return saved, ctx.Err()
	}
	for _, old := range previous {
		if old.ObservedAt.After(now.At) {
			return saved, errors.New("fleet observation clock moved backwards")
		}
	}
	hardware := map[string]inventory.Asset{}
	accounts := map[string]bool{}
	var hardwareErr error
	for _, node := range s.Plan.Nodes {
		if accounts[node.Account] {
			continue
		}
		accounts[node.Account] = true
		assets, err := cloud.bareMetal(ctx, node.Account, s.Plan.Site)
		if err != nil {
			hardwareErr = errors.Join(hardwareErr, fmt.Errorf("read fleet hardware account %s: %w", node.Account, err))
			continue
		}
		for _, planned := range s.Plan.Nodes {
			if planned.Account == node.Account {
				hardware[planned.SystemID] = assets[planned.SystemID]
			}
		}
	}
	resources := s.observationResources(now, previous, hardware)
	report := localruntime.Report{Sequence: prior.Sequence + 1, Resources: &resources}
	err = cloud.request(ctx, projecthttp.Request{Target: observation, Method: http.MethodPut, Status: http.StatusOK}, report, &saved)
	if err == nil && (saved.ID != id || saved.Sequence != report.Sequence) {
		err = errors.New("fleet observation acknowledgment mismatch")
	}
	return saved, errors.Join(err, hardwareErr)
}

func (p Plan) ObservationResourceID() string {
	return "fleet:" + digest([]byte(p.ID+"\x00"+p.Site+"\x00"+p.Tenant+"\x00"+p.Project))
}

func (s Station) fleetPrevious(snapshot localruntime.Snapshot) (map[string]localruntime.FleetSample, error) {
	result := map[string]localruntime.FleetSample{}
	fleetID := s.Plan.ObservationResourceID()
	for _, r := range snapshot.Resources {
		if r.Fleet == nil || (r.Kind != localruntime.FleetKind && r.Kind != localruntime.FleetNodeKind) ||
			(r.Kind == localruntime.FleetKind && r.ID != fleetID) || (r.Kind == localruntime.FleetNodeKind && r.Parent != fleetID) {
			return nil, errors.New("connector already carries a different inventory source")
		}
		result[r.ID] = *r.Fleet
	}
	return result, nil
}

func (s Station) observationResources(current FleetObservation, prior map[string]localruntime.FleetSample, assets map[string]inventory.Asset) []localruntime.Resource {
	id := s.Plan.ObservationResourceID()
	root := localruntime.FleetSample{PlanSHA256: s.Plan.digest(), ObservedAt: current.At, APIReady: &current.APIReady, APILatencyMS: current.APILatencyMS}
	if s.Plan.Enrollment != nil {
		root.PodConnector = s.Plan.Enrollment.Connector
	}
	fillTimeline(&root, prior[id], []string{"api"})
	rootState := "degraded"
	if current.APIReady {
		rootState = "running"
	}
	resources := []localruntime.Resource{{ID: id, Kind: localruntime.FleetKind, Name: s.Plan.ID, State: rootState, Runtime: s.Plan.Version, Fleet: &root}}
	for i, node := range s.Plan.Nodes {
		data := current.Nodes[i]
		sample := localruntime.FleetSample{ObservedAt: current.At, Rack: node.Rack, Role: node.Role, SystemUUID: node.SystemID,
			NodeUID: data.UID, Node: data.Condition, Host: "unreachable", Service: data.Service, Power: "unknown", Hardware: "unknown", Etcd: data.EtcdReady,
			Metrics: map[string]uint64{}}
		if data.Reachable {
			sample.Host = "reachable"
		}
		if sample.Service == "" {
			sample.Service = "unknown"
		}
		a := assets[node.SystemID]
		if a.ID == node.SystemID && a.OwnershipRevision == node.OwnershipRevision && a.State == "observed" &&
			!a.ObservedAt.Before(current.At.Add(-15*time.Minute)) && !a.ObservedAt.After(current.At.Add(time.Minute)) {
			if localruntime.FleetState("power", a.Status) {
				sample.Power = a.Status
			}
			if a.BareMetal != nil && localruntime.FleetState("hardware", a.BareMetal.Health) {
				sample.Hardware = a.BareMetal.Health
			}
		}
		for metric, val := range data.Metrics {
			if localruntime.FleetMetric(metric) && val <= localruntime.FleetMetricMax {
				sample.Metrics[metric] = val
			}
		}
		nodeID := id + ":node:" + digest([]byte(node.SystemID))
		before := prior[nodeID]
		if before.NodeUID != "" && sample.NodeUID != "" && before.NodeUID != sample.NodeUID {
			before = localruntime.FleetSample{}
		}
		addFleetCPU(&sample, before)
		layers := []string{"power", "hardware", "host", "service", "node"}
		if node.Role == "server" {
			layers = append(layers, "etcd")
		}
		fillTimeline(&sample, before, layers)
		state := "unknown"
		switch {
		case sample.Power == "off":
			state = "stopped"
		case sample.Node == "ready" && sample.Host == "reachable":
			state = "running"
		case sample.Node != "unknown" || sample.Host == "reachable":
			state = "degraded"
		}
		resources = append(resources, localruntime.Resource{ID: nodeID, Parent: id, Kind: localruntime.FleetNodeKind, Name: node.Name,
			State: state, CPUMilli: data.Allocatable.CPUMilli, MemoryBytes: data.Allocatable.MemoryBytes,
			DiskBytes: data.Allocatable.EphemeralBytes, Fleet: &sample})
	}
	return resources
}

func fillTimeline(sample *localruntime.FleetSample, previous localruntime.FleetSample, layers []string) {
	value := func(v localruntime.FleetSample, layer string) string {
		switch layer {
		case "power":
			return v.Power
		case "hardware":
			return v.Hardware
		case "host":
			return v.Host
		case "service":
			return v.Service
		case "node":
			return v.Node
		case "api":
			return fleetReadiness(v.APIReady)
		case "etcd":
			return fleetReadiness(v.Etcd)
		}
		return ""
	}
	events := append([]localruntime.FleetEvent(nil), previous.Timeline...)
	for _, layer := range layers {
		now := value(*sample, layer)
		if now != value(previous, layer) || previous.ObservedAt.IsZero() {
			events = append(events, localruntime.FleetEvent{At: sample.ObservedAt, Layer: layer, State: now})
		}
	}
	sample.Timeline = events[max(0, len(events)-localruntime.MaxFleetTimeline):]
}

func fleetReadiness(flag *bool) string {
	if flag == nil {
		return "unknown"
	}
	if *flag {
		return "ready"
	}
	return "not_ready"
}

func addFleetCPU(sample *localruntime.FleetSample, before localruntime.FleetSample) {
	if sample.Host != "reachable" || before.Host != "reachable" || !sample.ObservedAt.After(before.ObservedAt) ||
		sample.ObservedAt.Sub(before.ObservedAt) > 5*time.Minute {
		return
	}
	total, totalOK := sample.Metrics["cpu_total_ticks"]
	idle, idleOK := sample.Metrics["cpu_idle_ticks"]
	oldTotal, oldTotalOK := before.Metrics["cpu_total_ticks"]
	oldIdle, oldIdleOK := before.Metrics["cpu_idle_ticks"]
	if !totalOK || !idleOK || !oldTotalOK || !oldIdleOK || total <= oldTotal || idle < oldIdle {
		return
	}
	window := total - oldTotal
	idleTicks := idle - oldIdle
	if idleTicks <= window {
		sample.Metrics["host_cpu_busy_permille"] = (window - idleTicks) * 1000 / window
	}
}
