package provider

import (
	"context"
	"math"
	"regexp"
)

type WorkloadRestartChange struct {
	WorkloadScaleTarget
	Generation int64 `json:"generation,string"`
	Replicas   int   `json:"replicas"`
}

func (c WorkloadRestartChange) Valid() bool {
	return c.WorkloadScaleTarget.Valid() && c.Generation > 0 && c.Generation < math.MaxInt64 &&
		c.Replicas > 0 && c.Replicas <= MaxWorkloadScaleReplicas
}

type WorkloadRestarter interface {
	PrepareWorkloadRestart(context.Context, WorkloadRestartChange, string, WorkloadDispatch) (func(context.Context) (string, error), error)
	ObserveWorkloadRestart(context.Context, WorkloadRestartChange, string) (ActionResult, error)
	CloseIdleConnections()
}

var kubernetesGitVersion = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+([-+][A-Za-z0-9][A-Za-z0-9.\-+]*)?$`)

func ValidKubernetesGitVersion(value string) bool {
	return len(value) <= 96 && kubernetesGitVersion.MatchString(value)
}

type WorkloadRestartObservation struct {
	WorkloadConvergence
	Marker string `json:"restart_operation"`
}

func (c WorkloadRestartObservation) MatchesRestart(change WorkloadRestartChange, operation string) bool {
	return change.Valid() && operation != "" && c.Marker == operation && c.Generation == change.Generation+1 &&
		c.Matches(change.Kind, change.Replicas)
}
