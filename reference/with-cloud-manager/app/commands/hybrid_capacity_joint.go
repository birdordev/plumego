package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/app/fleet"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/internal/provider"
)

type hybridJoint struct {
	Plan             fleet.Plan `json:"fleet_plan"`
	PlanSHA256       string     `json:"fleet_plan_sha256"`
	KubernetesAnchor string     `json:"kubernetes_anchor"`
	MaximumAPIMS     int64      `json:"maximum_site_api_ms"`
}

type hybridJointEvidence struct {
	PlanSHA256   string `json:"fleet_plan_sha256"`
	RosterSHA256 string `json:"node_roster_sha256,omitempty"`
	Nodes        int    `json:"nodes"`
	Issue        string `json:"issue,omitempty"`
}

type hybridRoster struct {
	caseFleet, caseNodes string
	nodes                map[string]fleet.Node
	bareMetal            map[string]fleet.Node
	fleetID, kubeID      string
	planSHA, version     string
	podConnector         string
	maxAPIReadMS         int64
}

func prepareHybridRoster(m *hybridManifest) (*hybridRoster, error) {
	j := m.Joint
	if j == nil {
		for _, c := range m.Cases {
			if c.ResourceKind == localruntime.FleetKind {
				return nil, errHybridManifest
			}
		}
		return nil, nil
	}
	if err := j.Plan.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", errHybridManifest, err)
	}
	plan := j.Plan
	if m.Revision == "" || plan.Tenant != m.Tenant || plan.Project != m.Project || len(plan.Nodes) != 20 || plan.Enrollment == nil ||
		!provider.ValidWorkloadUID(j.KubernetesAnchor) || j.MaximumAPIMS < 1 || j.MaximumAPIMS > 120000 {
		return nil, errHybridManifest
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return nil, err
	}
	if hybridSHA(raw) != j.PlanSHA256 {
		return nil, fmt.Errorf("%w: fleet plan hash differs", errHybridManifest)
	}
	r := &hybridRoster{nodes: make(map[string]fleet.Node, 20), bareMetal: make(map[string]fleet.Node, 20),
		fleetID: plan.ObservationResourceID(), kubeID: "kube:" + hybridSHA([]byte(j.KubernetesAnchor)),
		planSHA: j.PlanSHA256, version: plan.Version, podConnector: plan.Enrollment.Connector, maxAPIReadMS: j.MaximumAPIMS}
	accounts := make(map[string]int)
	for _, node := range plan.Nodes {
		r.nodes[node.Name], r.bareMetal[node.SystemID] = node, node
		accounts[node.Account]++
	}
	providers := make(map[string]bool, 3)
	scopes := make(map[[3]string]bool)
	for _, c := range m.Cases {
		switch c.Source {
		case "public-cloud":
			scope := [3]string{c.Provider, c.Account, c.Region}
			if scopes[scope] || c.MinItems != c.MinMeasured {
				return nil, errHybridManifest
			}
			scopes[scope], providers[c.Provider] = true, true
		case "redfish":
			if accounts[c.Account] == 0 || c.MinItems != accounts[c.Account] || c.Region != plan.Site || c.SystemUUID != "" {
				return nil, errHybridManifest
			}
			delete(accounts, c.Account)
		case "connector":
			if err := r.bindConnector(c); err != nil {
				return nil, err
			}
		}
	}
	if len(accounts) != 0 || len(providers) != 3 || r.caseFleet == "" || r.caseNodes == "" {
		return nil, fmt.Errorf("%w: missing site, node metrics or priority cloud coverage", errHybridManifest)
	}
	return r, nil
}

func (p *hybridRoster) bindConnector(c hybridCase) error {
	switch c.ResourceKind {
	case localruntime.FleetKind:
		if p.caseFleet != "" || c.Connector == p.podConnector || c.MinItems != len(p.nodes) || c.MinMeasured != 0 {
			return errHybridManifest
		}
		p.caseFleet = c.Name
	case "kubernetes-node":
		if p.caseNodes != "" || c.Connector != p.podConnector || c.MinItems != len(p.nodes) || c.MinMeasured != len(p.nodes) {
			return errHybridManifest
		}
		p.caseNodes = c.Name
	}
	return nil
}

func (p *hybridRoster) rosterDigest(identities map[string]string) string {
	if len(identities) != len(p.nodes) {
		return ""
	}
	seen := make(map[string]bool, len(identities))
	rows := make([]string, 0, len(identities))
	for name, identity := range identities {
		if identity == "" || seen[identity] {
			return ""
		}
		seen[identity] = true
		rows = append(rows, name+"\x00"+identity)
	}
	slices.Sort(rows)
	return hybridSHA([]byte(strings.Join(rows, "\x00")))
}

func (p *hybridRoster) matchFleetRoot(r localruntime.Resource, now time.Time, c hybridCase) bool {
	f := r.Fleet
	return r.ID == p.fleetID && r.Parent == "" && r.Runtime == p.version && r.State == "running" && f != nil &&
		f.PlanSHA256 == p.planSHA && f.PodConnector == p.podConnector && c.fresh(now, f.ObservedAt) &&
		f.APIReady != nil && *f.APIReady && f.APILatencyMS >= 0 && f.APILatencyMS <= p.maxAPIReadMS
}

func (p *hybridRoster) fleetRoster(c hybridCase, resources []localruntime.Resource, now time.Time, observed time.Time) (hybridReading, error) {
	var result hybridReading
	identities := make(map[string]string, len(p.nodes))
	var root bool
	var sampled time.Time
	for _, r := range resources {
		if r.Fleet == nil || !sampled.IsZero() && !r.Fleet.ObservedAt.Equal(sampled) {
			return result, errHybridEvidence
		}
		sampled = r.Fleet.ObservedAt
		if r.Kind == localruntime.FleetKind {
			if root || !p.matchFleetRoot(r, now, c) || r.Fleet.ObservedAt.After(observed.Add(30*time.Second)) {
				return result, errHybridEvidence
			}
			result.OldestObservation = oldest(result.OldestObservation, r.Fleet.ObservedAt)
			root = true
			continue
		}
		f := r.Fleet
		node, ok := p.nodes[r.Name]
		if r.Kind != localruntime.FleetNodeKind || r.Parent != p.fleetID || r.State != "running" || !ok || identities[r.Name] != "" ||
			r.ID != p.fleetID+":node:"+hybridSHA([]byte(node.SystemID)) || !provider.ValidWorkloadUID(f.NodeUID) ||
			f.SystemUUID != node.SystemID || f.Role != node.Role || f.Rack != node.Rack || f.Host != "reachable" ||
			f.Service != "active" || f.Power != "on" || f.Node != "ready" || f.Hardware != "ok" || !c.fresh(now, f.ObservedAt) ||
			f.ObservedAt.After(observed.Add(30*time.Second)) || node.Role == "server" && (f.Etcd == nil || !*f.Etcd) ||
			r.CPUMilli < 0 || r.MemoryBytes < 0 || r.DiskBytes < 0 || !result.addCapacity(r.CPUMilli, r.MemoryBytes, uint64(r.DiskBytes)) {
			return result, errHybridEvidence
		}
		identities[r.Name] = hybridSHA([]byte(f.NodeUID))
		result.Items++
		result.OldestObservation = oldest(result.OldestObservation, f.ObservedAt)
	}
	result.RosterSHA256 = p.rosterDigest(identities)
	if !root || result.RosterSHA256 == "" {
		return result, errHybridEvidence
	}
	return result, nil
}

func hybridSHA(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
