package provider

import (
	"context"
	"regexp"
	"time"
)

var instanceTypePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

func ValidInstanceType(size string) bool {
	return instanceTypePattern.MatchString(size)
}

type InstanceResize struct {
	ID              string
	CurrentType     string
	TargetType      string
	AcceptAutoStart bool
}

func (r InstanceResize) Valid() bool {
	return r.ID != "" && r.CurrentType != r.TargetType &&
		ValidInstanceType(r.CurrentType) && ValidInstanceType(r.TargetType)
}

func (r InstanceResize) ValidFor(name string) bool {
	switch name {
	case TencentCVM, AlibabaECS, HuaweiECS:
		return r.Valid() && r.AcceptAutoStart == (name == TencentCVM)
	default:
		return false
	}
}

func InstanceRunningState(name string) string {
	switch name {
	case TencentCVM:
		return "RUNNING"
	case AlibabaECS:
		return "Running"
	case HuaweiECS:
		return "ACTIVE"
	default:
		return ""
	}
}

func InstanceStoppedState(name string) string {
	switch name {
	case TencentCVM:
		return "STOPPED"
	case AlibabaECS:
		return "Stopped"
	case HuaweiECS:
		return "SHUTOFF"
	default:
		return ""
	}
}

type InstanceResizer interface {
	PrepareInstanceResize(context.Context, Scope, InstanceResize) (InstanceResizePlan, error)
	ObserveInstanceResize(context.Context, Scope, InstanceResize, InstanceResizeEvidence) (InstanceResizeObservation, error)
}

type InstanceResizePlan struct {
	Apply             func(context.Context) (InstanceResizeDispatchReceipt, error)
	PreviousRequestID string
	AuditMarker       string
}

type InstanceResizeDispatchReceipt struct {
	RequestID      string
	TraceRequestID string
}

type InstanceResizeEvidence struct {
	RequestID         string
	PreviousRequestID string
	AuditMarker       string
	DispatchedAt      time.Time
	TraceRequestID    string
	TraceAcceptedAt   time.Time
}

type InstanceResizeObservation struct {
	Result             ActionResult
	State              string
	RequestID          string
	RecoveredFromAudit bool
}

type InstanceResizeOptions struct {
	Zone  string
	Types []string
}
