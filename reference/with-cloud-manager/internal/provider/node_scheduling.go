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

type NodeScheduler interface {
	PrepareNodeScheduling(context.Context, NodeSchedulingChange, string) (func(context.Context) (string, error), error)
	ObserveNodeScheduling(context.Context, NodeSchedulingChange, string) (ActionResult, error)
	CloseIdleConnections()
}
