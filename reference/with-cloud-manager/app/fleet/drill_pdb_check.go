package fleet

import (
	"errors"
	"net/http"
	"time"

	"with-cloud-manager/internal/provider"
)

type PDBDrillResult struct {
	Target      PDBDrill `json:"target"`
	PodUID      string   `json:"pod_uid"`
	BudgetUID   string   `json:"budget_uid"`
	Generations [3]int64 `json:"generations"`
}

func (r *DrillReport) checkPDBBlock(plan Plan, target string, baseline, during, after DrillSample) error {
	if plan.PDBDrill == nil || !plan.PDBDrill.valid() || !labelPattern.MatchString(target) {
		return errors.New("PDB block drill requires an approved test Pod, PDB and node")
	}
	var previous time.Time
	var generations [3]int64
	for i, sample := range []DrillSample{baseline, during, after} {
		probe := sample.PDBProbe
		if probe == nil || probe.Target != *plan.PDBDrill || probe.Node != target ||
			!provider.ValidWorkloadUID(probe.PodUID) || !provider.ValidWorkloadUID(probe.BudgetUID) ||
			probe.Generation <= 0 || probe.StartedAt.IsZero() || probe.StartedAt.Before(sample.Observation.At) ||
			!previous.Before(sample.Observation.At) || !probe.FinishedAt.After(probe.StartedAt) ||
			!sample.witnessedPDBNode(probe) {
			return errors.New("PDB drill requires a matching dry-run witness for every phase")
		}
		generations[i] = probe.Generation
		previous = probe.FinishedAt
		if i == 1 {
			if probe.DisruptionsAllowed != 0 || probe.HTTPStatus != http.StatusTooManyRequests || probe.Cause != pdbRejectionCause {
				return errors.New("Kubernetes did not report a PDB rejection during the drill")
			}
		} else if probe.DisruptionsAllowed != 1 || (probe.HTTPStatus != http.StatusOK && probe.HTTPStatus != http.StatusCreated) || probe.Cause != "" {
			return errors.New("baseline and recovery must allow the test dry-run eviction")
		}
	}
	old, blocked, recovered := baseline.PDBProbe, during.PDBProbe, after.PDBProbe
	if old.PodUID != blocked.PodUID || old.PodUID != recovered.PodUID ||
		old.BudgetUID != blocked.BudgetUID || old.BudgetUID != recovered.BudgetUID ||
		old.NodeUID != blocked.NodeUID || old.NodeUID != recovered.NodeUID ||
		generations[0] >= generations[1] || generations[1] >= generations[2] {
		return errors.New("PDB drill requires the same identities and a budget change at each phase")
	}
	r.PDB = &PDBDrillResult{Target: old.Target, PodUID: old.PodUID, BudgetUID: old.BudgetUID, Generations: generations}
	r.ObservedRecoveryMS = recovered.FinishedAt.Sub(during.Observation.At).Milliseconds()
	return nil
}

func (s DrillSample) witnessedPDBNode(probe *DrillPDBProbe) bool {
	for _, node := range s.Observation.Nodes {
		if node.Name == probe.Node {
			return node.UID == probe.NodeUID && drillReady(node)
		}
	}
	return false
}
