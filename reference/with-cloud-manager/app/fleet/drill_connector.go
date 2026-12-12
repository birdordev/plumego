package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/internal/provider"
)

type DrillConnectorSnapshot struct {
	ReadAt      time.Time `json:"read_at"`
	CollectedAt time.Time `json:"collected_at"`
	SHA256      string    `json:"sha256"`
	RosterSHA   string    `json:"node_roster_sha256"`
}

func (s Station) captureDrillConnector(ctx context.Context, c Cloud, id string, nodes []NodeObservation) (localruntime.Connector, DrillConnectorSnapshot, error) {
	var snapshot localruntime.Snapshot
	var witness DrillConnectorSnapshot
	if !labelPattern.MatchString(id) || c.project == nil || s.Plan.Enrollment != nil && id == s.Plan.Enrollment.Connector {
		return snapshot.Connector, witness, errors.New("dedicated fleet observation connector required")
	}
	target := c.project.JoinPath("local-connectors", id)
	if err := c.request(ctx, projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK}, nil, &snapshot); err != nil {
		return snapshot.Connector, witness, err
	}
	if snapshot.ID != id {
		return snapshot.Connector, witness, errors.New("unexpected drill connector identity")
	}
	var err error
	witness, err = s.Plan.drillConnectorSnapshot(snapshot, nodes, time.Now().UTC())
	return snapshot.Connector, witness, err
}

func (p Plan) drillConnectorSnapshot(snapshot localruntime.Snapshot, nodes []NodeObservation, readAt time.Time) (DrillConnectorSnapshot, error) {
	result := DrillConnectorSnapshot{ReadAt: readAt, RosterSHA: p.drillRosterSHA(nodes)}
	if len(snapshot.Resources) != len(p.Nodes)+1 || result.RosterSHA == "" {
		return result, errors.New("drill snapshot requires the entire approved fleet")
	}
	byID := make(map[string]localruntime.Resource, len(snapshot.Resources))
	for _, item := range snapshot.Resources {
		if _, exists := byID[item.ID]; exists {
			return result, errors.New("duplicate drill snapshot resource")
		}
		byID[item.ID] = item
	}
	rootID := p.ObservationResourceID()
	root := byID[rootID]
	expectedConnector := ""
	if p.Enrollment != nil {
		expectedConnector = p.Enrollment.Connector
	}
	if root.Kind != localruntime.FleetKind || root.Parent != "" || root.Name != p.ID || root.Runtime != p.Version ||
		root.State != "running" || root.Fleet == nil || root.Fleet.PlanSHA256 != p.digest() ||
		root.Fleet.PodConnector != expectedConnector || root.Fleet.APIReady == nil || !*root.Fleet.APIReady {
		return result, errors.New("drill snapshot root does not match the approved plan")
	}
	result.CollectedAt = root.Fleet.ObservedAt
	for i, planned := range p.Nodes {
		item := byID[rootID+":node:"+digest([]byte(planned.SystemID))]
		f := item.Fleet
		if item.Kind != localruntime.FleetNodeKind || item.Parent != rootID || item.Name != planned.Name || item.State != "running" ||
			f == nil || !f.ObservedAt.Equal(result.CollectedAt) || f.SystemUUID != planned.SystemID || f.NodeUID != nodes[i].UID ||
			f.Role != planned.Role || f.Rack != planned.Rack || f.Node != "ready" || f.Host != "reachable" || f.Service != "active" ||
			planned.Role == "server" && (f.Etcd == nil || !*f.Etcd) {
			return result, errors.New("drill snapshot node does not match the observed healthy fleet")
		}
	}
	resources := slices.Clone(snapshot.Resources)
	slices.SortFunc(resources, func(a, b localruntime.Resource) int { return strings.Compare(a.ID, b.ID) })
	data, err := json.Marshal(resources)
	if err != nil {
		return result, err
	}
	result.SHA256 = digest(data)
	if !result.valid(snapshot.Connector) {
		return result, errors.New("invalid connector drill snapshot timestamps or identity")
	}
	return result, nil
}

func (r *DrillReport) checkConnectorLoss(p Plan, baseline, during, after DrillSample) error {
	for _, sample := range []DrillSample{baseline, during, after} {
		if sample.Snapshot == nil || sample.Connector == nil || !sample.Snapshot.valid(*sample.Connector) ||
			sample.Snapshot.ReadAt.Before(sample.Observation.At) ||
			sample.Snapshot.RosterSHA != p.drillRosterSHA(sample.Observation.Nodes) {
			return errors.New("connector loss requires a complete fleet snapshot witness for every phase")
		}
	}
	base, down, up := baseline.Connector, during.Connector, after.Connector
	retained, outage, recovered := baseline.Snapshot, during.Snapshot, after.Snapshot
	if base.Registration != down.Registration || base.Registration != up.Registration ||
		p.Enrollment != nil && base.ID == p.Enrollment.Connector ||
		base.Status != "online" || down.Status != "offline" || up.Status != "online" ||
		!retained.ReadAt.Before(during.Observation.At) || !outage.ReadAt.Before(after.Observation.At) ||
		down.Sequence < base.Sequence || down.LastSeenAt.Before(*base.LastSeenAt) ||
		!base.ObservedAt.Equal(*down.ObservedAt) || !retained.CollectedAt.Equal(outage.CollectedAt) ||
		retained.SHA256 != outage.SHA256 {
		return errors.New("connector outage did not retain the original fleet snapshot")
	}
	if up.Sequence <= down.Sequence || !up.LastSeenAt.After(*down.LastSeenAt) ||
		!up.ObservedAt.After(*down.ObservedAt) || !recovered.CollectedAt.After(outage.ReadAt) ||
		outage.SHA256 == recovered.SHA256 {
		return errors.New("connector recovery did not publish a fleet snapshot collected after the outage witness")
	}
	r.ObservedRecoveryMS = recovered.ReadAt.Sub(during.Observation.At).Milliseconds()
	r.RetainedSHA, r.RecoveredSHA = retained.SHA256, recovered.SHA256
	return nil
}

func (w DrillConnectorSnapshot) valid(c localruntime.Connector) bool {
	const maxClockSkew = 30 * time.Second
	return labelPattern.MatchString(c.ID) && provider.ValidWorkloadUID(c.Agent) && c.Sequence > 0 &&
		c.LastSeenAt != nil && c.ObservedAt != nil && !w.CollectedAt.IsZero() && !w.ReadAt.IsZero() &&
		!w.CollectedAt.After(w.ReadAt) && !w.CollectedAt.After(c.ObservedAt.Add(maxClockSkew)) &&
		!c.ObservedAt.After(*c.LastSeenAt) && !c.LastSeenAt.After(w.ReadAt.Add(maxClockSkew)) &&
		shaPattern.MatchString(w.SHA256) && shaPattern.MatchString(w.RosterSHA)
}

func (p Plan) drillRosterSHA(observed []NodeObservation) string {
	if len(observed) != len(p.Nodes) {
		return ""
	}
	uids := make([]string, 0, len(observed))
	seen := make(map[string]bool, len(observed))
	for i, n := range observed {
		if n.Name != p.Nodes[i].Name || !provider.ValidWorkloadUID(n.UID) || seen[n.UID] {
			return ""
		}
		seen[n.UID] = true
		uids = append(uids, n.UID)
	}
	return digest([]byte(strings.Join(uids, "\x00")))
}
