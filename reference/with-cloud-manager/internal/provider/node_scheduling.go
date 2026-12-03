package provider

import "context"

type NodeSchedulingChange struct {
	UID           string `json:"uid"`
	Name          string `json:"name"`
	Unschedulable bool   `json:"unschedulable"`
}

func (c NodeSchedulingChange) Valid() bool {
	return ValidWorkloadUID(c.UID) && ValidWorkloadName(c.Name)
}

type NodeSchedulingObservation struct {
	UID           string `json:"uid"`
	Name          string `json:"name"`
	Unschedulable *bool  `json:"unschedulable"`
	Operation     string `json:"operation_id"`
	Ready         string `json:"ready"`
}

func (o NodeSchedulingObservation) Matches(change NodeSchedulingChange, operation string) bool {
	return o.UID == change.UID && o.Name == change.Name && o.Unschedulable != nil &&
		*o.Unschedulable == change.Unschedulable && o.Operation == operation &&
		(o.Ready == "True" || (change.Unschedulable && (o.Ready == "False" || o.Ready == "Unknown")))
}

type NodeSchedulingDispatch struct {
	OperationID       string
	KubernetesVersion string
	BeforeWrite       func(context.Context) error
}

type NodeScheduler interface {
	PrepareNodeScheduling(context.Context, NodeSchedulingChange, NodeSchedulingDispatch) (func(context.Context) (string, error), error)
	ObserveNodeScheduling(context.Context, NodeSchedulingChange, string) (ActionResult, error)
	CloseIdleConnections()
}
