package fleet

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/internal/provider"
)

type PDBDrill struct {
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	Budget    string `json:"budget"`
}

func (d PDBDrill) valid() bool {
	return labelPattern.MatchString(d.Namespace) && d.Namespace != "default" && !strings.HasPrefix(d.Namespace, "kube-") &&
		labelPattern.MatchString(d.Pod) && labelPattern.MatchString(d.Budget)
}

type DrillPDBProbe struct {
	Target             PDBDrill  `json:"target"`
	PodUID             string    `json:"pod_uid"`
	BudgetUID          string    `json:"budget_uid"`
	Node               string    `json:"node"`
	NodeUID            string    `json:"node_uid"`
	Generation         int64     `json:"generation"`
	DisruptionsAllowed int       `json:"disruptions_allowed"`
	HTTPStatus         int       `json:"http_status"`
	Cause              string    `json:"cause,omitempty"`
	StartedAt          time.Time `json:"started_at"`
	FinishedAt         time.Time `json:"finished_at"`
}

type pdbProbeObject struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Namespace         string            `json:"namespace"`
		Name              string            `json:"name"`
		UID               string            `json:"uid"`
		ResourceVersion   string            `json:"resourceVersion"`
		Generation        int64             `json:"generation"`
		DeletionTimestamp *time.Time        `json:"deletionTimestamp"`
		Labels            map[string]string `json:"labels"`
	} `json:"metadata"`
}

func (o pdbProbeObject) valid(apiVersion, kind, namespace, name string) bool {
	m := o.Metadata
	return o.APIVersion == apiVersion && o.Kind == kind && m.Namespace == namespace && m.Name == name &&
		provider.ValidWorkloadUID(m.UID) && len(m.ResourceVersion) > 0 && len(m.ResourceVersion) <= 128 &&
		m.DeletionTimestamp == nil
}

type pdbProbePod struct {
	pdbProbeObject
	Spec struct {
		NodeName string `json:"nodeName"`
	} `json:"spec"`
	Status struct {
		Phase      string `json:"phase"`
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
	} `json:"status"`
}

type pdbProbeBudget struct {
	pdbProbeObject
	Spec struct {
		MinAvailable *int `json:"minAvailable"`
		Selector     *struct {
			MatchLabels      map[string]string `json:"matchLabels"`
			MatchExpressions []any             `json:"matchExpressions"`
		} `json:"selector"`
	} `json:"spec"`
	Status struct {
		ObservedGeneration int64 `json:"observedGeneration"`
		DisruptionsAllowed *int  `json:"disruptionsAllowed"`
		ExpectedPods       int   `json:"expectedPods"`
		CurrentHealthy     int   `json:"currentHealthy"`
		DesiredHealthy     int   `json:"desiredHealthy"`
	} `json:"status"`
}

type pdbProbeState struct {
	pod, podVersion       string
	node, nodeUID         string
	budget, budgetVersion string
	generation            int64
	allowed               int
}

func (s Station) CapturePDBProbe(ctx context.Context, sample DrillSample, caFile, tokenFile string) (DrillPDBProbe, error) {
	var proof DrillPDBProbe
	d := s.Plan.PDBDrill
	if d == nil || !d.valid() || sample.PlanSHA != s.Plan.digest() || sample.Observation.Site != s.Plan.Site ||
		!sample.Observation.APIReady || !labelPattern.MatchString(sample.ClusterUID) {
		return proof, errors.New("a fleet observation and approved PDB drill target are required")
	}
	base, err := projecthttp.BaseURL(s.Plan.Endpoint)
	if err != nil || base.Scheme != "https" || base.Path != "" {
		return proof, errors.New("PDB probe requires a fixed HTTPS endpoint")
	}
	client, token, err := loadDrillProbeClient(caFile, tokenFile)
	if err != nil {
		return proof, err
	}
	defer client.CloseIdleConnections()
	prober := pdbProbeClient{client: client, token: token}
	var anchor drillNamespace
	if err := prober.get(ctx, base.JoinPath(probeNamespacePath), &anchor); err != nil {
		return proof, err
	}
	if anchor.Kind != "Namespace" || anchor.Metadata.Name != "kube-system" || anchor.Metadata.UID != sample.ClusterUID {
		return proof, errors.New("PDB probe returned a different cluster identity")
	}
	return s.probePDB(ctx, prober, base, sample)
}

func (s Station) probePDB(ctx context.Context, prober pdbProbeClient, base *url.URL, sample DrillSample) (DrillPDBProbe, error) {
	target := *s.Plan.PDBDrill
	podURL := base.JoinPath("api/v1/namespaces", target.Namespace, "pods", target.Pod)
	budgetURL := base.JoinPath("apis/policy/v1/namespaces", target.Namespace, "poddisruptionbudgets", target.Budget)
	proof := DrillPDBProbe{Target: target, StartedAt: time.Now().UTC()}
	before, err := s.readPDBProbeState(ctx, prober, sample, podURL, budgetURL)
	if err != nil {
		return proof, err
	}
	proof.PodUID, proof.Node, proof.NodeUID = before.pod, before.node, before.nodeUID
	proof.BudgetUID, proof.Generation, proof.DisruptionsAllowed = before.budget, before.generation, before.allowed
	proof.HTTPStatus, proof.Cause, err = prober.dryRunEviction(ctx, podURL.JoinPath("eviction"), target, before)
	if err != nil {
		return proof, err
	}
	after, err := s.readPDBProbeState(ctx, prober, sample, podURL, budgetURL)
	if err != nil {
		return proof, err
	}
	if before != after {
		return proof, errors.New("test Pod or PDB changed during the dry-run probe; capture again")
	}
	proof.FinishedAt = time.Now().UTC()
	return proof, nil
}

func (s Station) readPDBProbeState(ctx context.Context, prober pdbProbeClient, sample DrillSample, podURL, budgetURL *url.URL) (pdbProbeState, error) {
	var pod pdbProbePod
	var budget pdbProbeBudget
	target := s.Plan.PDBDrill
	if err := prober.get(ctx, podURL, &pod); err != nil {
		return pdbProbeState{}, err
	}
	if err := prober.get(ctx, budgetURL, &budget); err != nil {
		return pdbProbeState{}, err
	}
	if !pod.valid("v1", "Pod", target.Namespace, target.Pod) || pod.Metadata.Labels[proofLabel] != s.Plan.ID ||
		!pod.ready() {
		return pdbProbeState{}, errors.New("PDB drill target must be a Ready Pod labeled for the approved plan")
	}
	status, selector, minAvailable := budget.Status, budget.Spec.Selector, budget.Spec.MinAvailable
	if !budget.valid("policy/v1", "PodDisruptionBudget", target.Namespace, target.Budget) ||
		budget.Metadata.Generation <= 0 || status.ObservedGeneration != budget.Metadata.Generation ||
		selector == nil || len(selector.MatchLabels) != 1 || selector.MatchLabels[proofLabel] != s.Plan.ID ||
		len(selector.MatchExpressions) != 0 || status.ExpectedPods != 1 || status.CurrentHealthy != 1 ||
		minAvailable == nil || (*minAvailable != 0 && *minAvailable != 1) || status.DesiredHealthy != *minAvailable ||
		status.DisruptionsAllowed == nil || *status.DisruptionsAllowed != 1-*minAvailable {
		return pdbProbeState{}, errors.New("test PDB must cover one healthy Pod and report a current integer budget of zero or one")
	}
	for _, planned := range s.Plan.Nodes {
		if planned.Name != pod.Spec.NodeName {
			continue
		}
		for _, observed := range sample.Observation.Nodes {
			if observed.Name == planned.Name && observed.Role == planned.Role && drillReady(observed) {
				return pdbProbeState{pod: pod.Metadata.UID, podVersion: pod.Metadata.ResourceVersion, node: observed.Name, nodeUID: observed.UID,
					budget: budget.Metadata.UID, budgetVersion: budget.Metadata.ResourceVersion, generation: budget.Metadata.Generation,
					allowed: *status.DisruptionsAllowed}, nil
			}
		}
	}
	return pdbProbeState{}, errors.New("test Pod is not on a Ready node in the approved fleet")
}

func (p pdbProbePod) ready() bool {
	ready := 0
	for _, condition := range p.Status.Conditions {
		if condition.Type == "Ready" {
			if condition.Status != "True" {
				return false
			}
			ready++
		}
	}
	return p.Status.Phase == "Running" && ready == 1
}
