package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/fleet"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func jointTestManifest(t *testing.T) hybridManifest {
	t.Helper()
	p := fleet.Plan{ID: "lab", Tenant: "t", Project: "p", Site: "room", Endpoint: "https://k3s.example.test:6443",
		PodCIDR: "10.42.0.0/16", ServiceCIDR: "10.43.0.0/16", Version: "v1.34.11+k3s1", BinarySHA256: strings.Repeat("a", 64),
		OSID: "ubuntu", OSVersion: "24.04", SSHUser: "operator",
		Enrollment: &fleet.Enrollment{Namespace: "fleet-connector", Principal: "reader", Connector: "private-k3s",
			Image: "example/connector@sha256:" + strings.Repeat("b", 64), Namespaces: []string{"apps"}}}
	for i := range 20 {
		role := "agent"
		if i < 3 {
			role = "server"
		}
		p.Nodes = append(p.Nodes, fleet.Node{Name: fmt.Sprintf("node-%02d", i), Role: role, Account: "bmc", OwnershipRevision: 3,
			Address: fmt.Sprintf("192.168.1.%d", i+20), SystemID: fmt.Sprintf("abcd1234-ab01-412a-9f9f-%012d", i)})
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	m := hybridManifest{Tenant: p.Tenant, Project: p.Project, Revision: strings.Repeat("e", 40), Rate: 24, Seconds: 1, Workers: 4, P95MS: 1000,
		Joint: &hybridJoint{Plan: p, PlanSHA256: hybridSHA(raw), KubernetesAnchor: "8e69126e-8810-4f17-a835-af128e66d540", MaximumAPIMS: 200},
		Cases: []hybridCase{
			{Name: "fleet", Source: "connector", Connector: "facility", ResourceKind: localruntime.FleetKind, MinItems: 20, MaxAgeSeconds: 60},
			{Name: "nodes", Source: "connector", Connector: p.Enrollment.Connector, ResourceKind: "kubernetes-node", MinItems: 20, MinMeasured: 20, MaxAgeSeconds: 60},
			{Name: "hardware", Source: "redfish", Provider: provider.Redfish, Account: "bmc", Region: p.Site, MinItems: 20, MaxAgeSeconds: 60},
		}}
	for _, cloud := range []string{provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS} {
		m.Cases = append(m.Cases, hybridCase{Name: cloud, Source: "public-cloud", Provider: cloud, Account: cloud, Region: "approved-region",
			MinItems: 1, MinMeasured: 1, MaxAgeSeconds: 60})
	}
	return m
}

func TestHybridJointManifestRequiresPriorityCloudsAndPlan(t *testing.T) {
	for name, mutate := range map[string]func(*hybridManifest){
		"cloud coverage": func(m *hybridManifest) { m.Cases = m.Cases[:len(m.Cases)-1] },
		"weak metrics":   func(m *hybridManifest) { m.Cases[1].MinMeasured-- },
		"revision":       func(m *hybridManifest) { m.Revision = "" },
		"plan change":    func(m *hybridManifest) { m.Joint.Plan.Nodes[19].OwnershipRevision++ },
		"wrong account":  func(m *hybridManifest) { m.Cases[2].Account = "other" },
		"old format":     func(m *hybridManifest) { m.Joint = nil },
	} {
		t.Run(name, func(t *testing.T) {
			m := jointTestManifest(t)
			mutate(&m)
			if _, err := prepareHybridRoster(&m); !errors.Is(err, errHybridManifest) {
				t.Fatalf("accepted weakened acceptance inputs: %v", err)
			}
		})
	}
}

func TestHybridJointSiteBindsBareMetalAndKubernetes(t *testing.T) {
	for _, mode := range []string{"pass", "different-node", "node-replaced-under-load", "ownership-change", "wrong-plan", "wrong-anchor", "old-kubelet", "cloud-coverage-gap", "stale-site", "unhealthy-etcd", "asset-api-denied"} {
		t.Run(mode, func(t *testing.T) {
			m := jointTestManifest(t)
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			fixture := jointFixture{test: t, manifest: m, mode: mode, now: time.Now().UTC().Add(-time.Second)}
			server := httptest.NewTLSServer(http.HandlerFunc(fixture.serve))
			defer server.Close()
			var output bytes.Buffer
			runErr := RunHybridCapacity(t.Context(), []string{"t", "p"}, server.URL, "fixture-only", bytes.NewReader(raw), &output, server.Client().Transport)
			var result hybridEvidence
			if err := json.Unmarshal(output.Bytes(), &result); err != nil {
				t.Fatalf("missing acceptance report: decode=%v run=%v", err, runErr)
			}
			if mode == "pass" {
				if runErr != nil || !result.ThresholdMet || result.Joint == nil || result.Joint.Nodes != 20 || result.Joint.RosterSHA256 == "" ||
					result.After["nodes"].Measured != 20 || result.After["hardware"].Items != 20 || result.Revision.Matched < 30 {
					t.Fatalf("incomplete joint report: %+v err=%v", result, runErr)
				}
				if strings.Contains(output.String(), m.Joint.KubernetesAnchor) || strings.Contains(output.String(), m.Joint.Plan.Nodes[0].SystemID) {
					t.Fatal("acceptance report leaked raw hardware or cluster identity")
				}
			} else if result.ThresholdMet || !errors.Is(runErr, errHybridThreshold) || result.Joint == nil {
				t.Fatalf("accepted wrong joint evidence: %+v err=%v", result, runErr)
			}
			switch mode {
			case "different-node":
				if result.Joint.Issue != "node_roster_mismatch" || len(result.After) != 0 {
					t.Fatalf("mismatched node should stop before load: %+v", result)
				}
			case "node-replaced-under-load":
				if result.Joint.RosterSHA256 == "" || result.AfterErrors["nodes"] == "" || fixture.nodeReads.Load() < 3 {
					t.Fatalf("node replacement should invalidate the verified roster: %+v", result)
				}
			case "asset-api-denied":
				for _, outcome := range result.Load {
					if outcome.Name == "hardware" && !strings.Contains(outcome.PreflightError, "HTTP 403") {
						t.Fatalf("asset read failure lost the HTTP status: %+v", outcome)
					}
				}
			}
		})
	}
}

type jointFixture struct {
	test      *testing.T
	manifest  hybridManifest
	mode      string
	now       time.Time
	nodeReads atomic.Int32
}

func (f *jointFixture) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fixture-only" || !strings.HasPrefix(r.URL.Path, "/v1/tenants/t/projects/p/") {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	var data any
	switch strings.TrimPrefix(r.URL.Path, "/v1/tenants/t/projects/p/") {
	case "local-connectors/facility":
		data = f.snapshot("facility", f.fleetResources())
	case "local-connectors/private-k3s":
		data = f.snapshot("private-k3s", f.kubeResources())
	case "assets":
		if f.mode == "asset-api-denied" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		data = f.bareMetal()
	case "governance/idle-instances":
		cloud := r.URL.Query().Get("account")
		peak := 30.0
		item := inventory.IdleInstance{Account: cloud, Provider: cloud, Region: "approved-region", ID: "instance", State: "active",
			Evidence: &inventory.IdleEvidenceView{From: f.now.Add(-provider.IdleWindow), Until: f.now, Expected: 168, CPU: 168,
				PeriodSeconds: 3600, CPUPeak: &peak, EvidenceSHA256: strings.Repeat("f", 64)}}
		items := []inventory.IdleInstance{item}
		if f.mode == "cloud-coverage-gap" && cloud == provider.HuaweiECS {
			items = append(items, inventory.IdleInstance{Account: cloud, Provider: cloud, Region: item.Region, ID: "missing-cpu", State: "active"})
		}
		data = inventory.IdleInstances{Items: items}
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set(models.BuildRevisionHeader, f.manifest.Revision)
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"data": data}); err != nil && r.Context().Err() == nil {
		f.test.Errorf("write fixture response: %v", err)
	}
}

func (f *jointFixture) snapshot(id string, resources []localruntime.Resource) localruntime.Snapshot {
	observed := f.now
	if f.mode == "stale-site" && id == "facility" {
		observed = observed.Add(-30 * time.Minute)
	}
	return localruntime.Snapshot{Connector: localruntime.Connector{Registration: localruntime.Registration{ID: id},
		Status: "online", ObservedAt: &observed, LastSeenAt: &f.now}, Resources: resources}
}

func (f *jointFixture) fleetResources() []localruntime.Resource {
	j := f.manifest.Joint
	root := j.Plan.ObservationResourceID()
	ok := true
	m := localruntime.FleetSample{PlanSHA256: j.PlanSHA256, APIReady: &ok, APILatencyMS: 20, ObservedAt: f.now, PodConnector: j.Plan.Enrollment.Connector}
	if f.mode == "wrong-plan" {
		m.PlanSHA256 = strings.Repeat("d", 64)
	}
	items := []localruntime.Resource{{ID: root, Name: j.Plan.ID, Kind: localruntime.FleetKind, Runtime: j.Plan.Version, State: "running", Fleet: &m}}
	for _, n := range j.Plan.Nodes {
		sample := &localruntime.FleetSample{ObservedAt: f.now, SystemUUID: n.SystemID, NodeUID: "uid-" + n.Name, Role: n.Role,
			Host: "reachable", Node: "ready", Service: "active", Hardware: "ok", Power: "on"}
		if n.Role == "server" {
			healthy := f.mode != "unhealthy-etcd"
			sample.Etcd = &healthy
		}
		items = append(items, localruntime.Resource{ID: root + ":node:" + hybridSHA([]byte(n.SystemID)), Parent: root,
			Kind: localruntime.FleetNodeKind, Name: n.Name, State: "running", Fleet: sample})
	}
	return items
}

func (f *jointFixture) kubeResources() []localruntime.Resource {
	j := f.manifest.Joint
	root := "kube:" + hybridSHA([]byte(j.KubernetesAnchor))
	if f.mode == "wrong-anchor" {
		root = "kube:" + hybridSHA([]byte("another-cluster"))
	}
	change := f.mode == "different-node" || f.mode == "node-replaced-under-load" && f.nodeReads.Add(1) > 1
	items := []localruntime.Resource{{ID: root, Name: "cluster", Kind: "kubernetes-cluster", Runtime: j.Plan.Version, State: "running"}}
	for i, n := range j.Plan.Nodes {
		uid := "uid-" + n.Name
		version := j.Plan.Version
		if i == 19 && change {
			uid = "changed-" + n.Name
		}
		if i == 19 && f.mode == "old-kubelet" {
			version = "v1.34.10+k3s1"
		}
		items = append(items, localruntime.Resource{ID: root + ":node:" + hybridSHA([]byte(uid)), Parent: root, Kind: "kubernetes-node",
			Name: n.Name, Runtime: version, State: "running", Utilization: &localruntime.Utilization{Source: "kubernetes-metrics", MeasuredAt: f.now, WindowMS: 15000}})
	}
	return items
}

func (f *jointFixture) bareMetal() inventory.Assets {
	j := f.manifest.Joint
	var page inventory.Assets
	for _, n := range j.Plan.Nodes {
		revision := n.OwnershipRevision
		if f.mode == "ownership-change" {
			revision++
		}
		page.Items = append(page.Items, inventory.Asset{Account: n.Account, Provider: provider.Redfish, Region: j.Plan.Site, Kind: provider.BareMetal,
			ID: n.SystemID, Project: f.manifest.Project, OwnershipRevision: revision, State: "observed", Status: "on", ObservedAt: f.now, LastFullSync: &f.now,
			BareMetal: &provider.BareMetalDetails{Health: "ok"}})
	}
	return page
}
