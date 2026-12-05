package publiccloud

import (
	"context"
	"crypto/rand"
	"slices"
	"strings"

	"with-cloud-manager/internal/provider"
)

const (
	tencentResizeInstanceAction = "ResetInstancesType"
	alibabaResizeInstanceAction = "ModifyInstanceSpec"
	huaweiResizeInstanceJob     = "resizeServer"
)

func (c *Client) PrepareInstanceResize(ctx context.Context, scope provider.Scope, change provider.InstanceResize) (provider.InstanceResizePlan, error) {
	if err := c.checkInstanceScope(scope, change.ID); err != nil {
		return provider.InstanceResizePlan{}, err
	}
	if !c.resizeObserverMatches(scope.Region, change) {
		return provider.InstanceResizePlan{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	if !change.ValidFor(c.name) || !slices.Contains(c.profile.InstanceResizeSizes, change.TargetType) {
		return provider.InstanceResizePlan{}, &provider.Failure{Kind: provider.Unsupported}
	}
	options, previous, err := c.instanceResizeOptions(ctx, scope, change.ID, change.CurrentType)
	if err != nil {
		return provider.InstanceResizePlan{}, err
	}
	if !slices.Contains(options.Types, change.TargetType) {
		return provider.InstanceResizePlan{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	var auditMarker string
	switch c.name {
	case provider.TencentCVM:
		auditMarker = "plumego-cvm-resize/" + strings.ToLower(rand.Text())
	case provider.AlibabaECS:
		auditMarker = "plumego-ecs-resize-" + strings.ToLower(rand.Text())
	}
	apply := func(ctx context.Context) (provider.InstanceResizeDispatchReceipt, error) {
		sender := c.writeRequestClient()
		sender.resizeWrite = true
		var receipt string
		var err error
		switch c.name {
		case provider.TencentCVM:
			receipt, err = sender.resizeTencentInstance(ctx, scope.Region, change, auditMarker)
		case provider.AlibabaECS:
			receipt, err = sender.resizeAlibabaInstance(ctx, scope.Region, change, auditMarker)
		default:
			return sender.resizeHuaweiInstance(ctx, scope.Region, change)
		}
		if err != nil {
			return provider.InstanceResizeDispatchReceipt{RequestID: receipt}, err
		}
		return sender.finishResizeWrite(receipt, "")
	}
	return provider.InstanceResizePlan{Apply: apply, PreviousRequestID: previous, AuditMarker: auditMarker}, nil
}

type resizePreflight struct {
	zone, previousRequestID string
}

func (c *Client) checkInstanceResize(ctx context.Context, region, id, current string) (resizePreflight, error) {
	blocked := &provider.Failure{Kind: provider.PreconditionFailed}
	stopped := provider.InstanceStoppedState(c.name)
	switch c.name {
	case provider.TencentCVM:
		row, err := c.describeTencentInstance(ctx, region, id)
		if err != nil {
			return resizePreflight{}, err
		}
		if row.InstanceState != stopped || row.InstanceType != current ||
			row.InstanceChargeType != "POSTPAID_BY_HOUR" || row.Placement.Zone == "" || row.LatestOperationState == "OPERATING" ||
			!slices.Contains([]string{"CLOUD_BASIC", "CLOUD_PREMIUM", "CLOUD_SSD", "CLOUD_BSSD"}, row.SystemDisk.DiskType) {
			return resizePreflight{}, blocked
		}
		for _, disk := range row.DataDisks {
			if !strings.HasPrefix(disk.DiskType, "CLOUD_") {
				return resizePreflight{}, blocked
			}
		}
		preflight := resizePreflight{zone: row.Placement.Zone}
		if resourceID.MatchString(row.LatestOperationRequestId) {
			preflight.previousRequestID = row.LatestOperationRequestId
		}
		return preflight, nil
	case provider.AlibabaECS:
		row, err := c.describeAlibabaInstance(ctx, region, id)
		if err != nil {
			return resizePreflight{}, err
		}
		if row.Status != stopped || row.InstanceType != current ||
			row.InstanceChargeType != "PostPaid" || row.SpotStrategy != "NoSpot" ||
			row.StoppedMode != "KeepCharging" || row.ZoneId == "" ||
			row.OperationLocks.LockReason == nil || len(row.OperationLocks.LockReason) != 0 {
			return resizePreflight{}, blocked
		}
		return resizePreflight{zone: row.ZoneId}, nil
	case provider.HuaweiECS:
		row, err := c.describeHuaweiInstance(ctx, region, id)
		if err != nil {
			return resizePreflight{}, err
		}
		if row.Status != stopped || row.Flavor.ID != current ||
			row.Metadata.ChargingMode != "0" || row.Locked == nil || *row.Locked || row.TaskState != "" || row.Zone == "" {
			return resizePreflight{}, blocked
		}
		return resizePreflight{zone: row.Zone}, nil
	default:
		return resizePreflight{}, &provider.Failure{Kind: provider.Unsupported}
	}
}

func (c *Client) ObserveInstanceResize(ctx context.Context, scope provider.Scope, change provider.InstanceResize, evidence provider.InstanceResizeEvidence) (provider.InstanceResizeObservation, error) {
	if err := c.checkInstanceScope(scope, change.ID); err != nil {
		return provider.InstanceResizeObservation{}, err
	}
	receipt := evidence.RequestID
	if !change.ValidFor(c.name) || !c.resizeObserverMatches(scope.Region, change) || (receipt != "" && !resourceID.MatchString(receipt)) {
		return provider.InstanceResizeObservation{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	var observed provider.InstanceResizeObservation
	var err error
	switch c.name {
	case provider.TencentCVM:
		observed, err = c.observeTencentInstanceResize(ctx, scope.Region, change, evidence)
	case provider.AlibabaECS:
		observed, err = c.observeAlibabaInstanceResize(ctx, scope.Region, change, evidence)
	default:
		observed, err = c.observeHuaweiInstanceResize(ctx, scope.Region, change, evidence)
	}
	if err == nil {
		c.recordResizeRead(observed)
	}
	return observed, err
}

func (c *Client) observeTencentInstanceResize(ctx context.Context, region string, change provider.InstanceResize, evidence provider.InstanceResizeEvidence) (provider.InstanceResizeObservation, error) {
	receipt, previous := evidence.RequestID, evidence.PreviousRequestID
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if (receipt == "" && (evidence.AuditMarker == "" || evidence.DispatchedAt.IsZero())) || (receipt != "" && receipt == previous) {
		return provider.InstanceResizeObservation{}, invalid
	}
	row, err := c.describeTencentInstance(ctx, region, change.ID)
	if err != nil {
		return provider.InstanceResizeObservation{}, err
	}
	pending := provider.InstanceResizeObservation{Result: provider.ActionPending}
	latest := row.LatestOperationRequestId
	if !resourceID.MatchString(latest) || latest == previous || (receipt != "" && latest != receipt) {
		return pending, nil
	}
	if row.LatestOperation != tencentResizeInstanceAction {
		if receipt == "" {
			return pending, nil
		}
		return provider.InstanceResizeObservation{}, invalid
	}
	switch row.LatestOperationState {
	case "OPERATING":
		return pending, nil
	case "FAILED":
		if receipt == "" {
			return pending, nil
		}
		return provider.InstanceResizeObservation{Result: provider.ActionFailed}, nil
	case "SUCCESS":
		if row.InstanceType != change.TargetType || row.InstanceState != "RUNNING" || row.InstanceChargeType != "POSTPAID_BY_HOUR" {
			return pending, nil
		}
		if receipt == "" {
			matched, err := c.tencentResizeAuditMatches(ctx, region, change, evidence, latest)
			if err != nil || !matched {
				return pending, err
			}
		}
		return provider.InstanceResizeObservation{Result: provider.ActionSucceeded, State: row.InstanceState,
			RequestID: latest, RecoveredFromAudit: receipt == ""}, nil
	default:
		return provider.InstanceResizeObservation{}, invalid
	}
}
