package provider

import (
	"context"
	"math"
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
	PrepareWorkloadRestart(context.Context, WorkloadRestartChange, string) (func(context.Context) (string, error), error)
	ObserveWorkloadRestart(context.Context, WorkloadRestartChange, string) (ActionResult, error)
	CloseIdleConnections()
}
