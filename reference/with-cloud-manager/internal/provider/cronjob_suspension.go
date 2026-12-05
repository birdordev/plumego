package provider

import (
	"context"
	"math"
)

type CronJobSuspensionChange struct {
	UID        string `json:"uid"`
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	Generation int64  `json:"generation,string"`
	Suspended  bool   `json:"suspended"`
}

func (c CronJobSuspensionChange) Valid() bool {
	return ValidWorkloadUID(c.UID) && ValidWorkloadNamespace(c.Namespace) && ValidWorkloadName(c.Name) &&
		c.Generation > 0 && c.Generation < math.MaxInt64
}

type CronJobSuspender interface {
	PrepareCronJobSuspension(context.Context, CronJobSuspensionChange, string, WorkloadDispatch) (func(context.Context) (string, error), error)
	ObserveCronJobSuspension(context.Context, CronJobSuspensionChange, string) (ActionResult, error)
	CloseIdleConnections()
}

type CronJobSuspensionObservation struct {
	UID        string `json:"uid"`
	Generation int64  `json:"generation,string"`
	Suspended  *bool  `json:"suspended"`
	Marker     string `json:"marker"`
}

func (o CronJobSuspensionObservation) Matches(change CronJobSuspensionChange, operation string) bool {
	return change.Valid() && ValidWorkloadUID(operation) && o.UID == change.UID && o.Generation == change.Generation+1 &&
		o.Suspended != nil && *o.Suspended == change.Suspended && o.Marker == operation
}
