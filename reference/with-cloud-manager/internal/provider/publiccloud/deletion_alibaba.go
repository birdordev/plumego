package publiccloud

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	"with-cloud-manager/internal/provider"
)

type alibabaDeletionOperator struct{ *Client }

func (c alibabaDeletionOperator) PreparePreservingDeletion(ctx context.Context, scope provider.Scope, id string) (provider.PreservedDeletionDisks, func(context.Context) (string, error), error) {
	if err := c.checkInstanceScope(scope, id); err != nil {
		return provider.PreservedDeletionDisks{}, nil, err
	}
	if !c.profile.AllowInstanceDelete {
		return provider.PreservedDeletionDisks{}, nil, &provider.Failure{Kind: provider.DeletionDisabled}
	}
	region := scope.Region
	plan, err := c.prepareAlibabaPreservedDisks(ctx, region, id)
	if err != nil {
		return provider.PreservedDeletionDisks{}, nil, err
	}
	return plan, func(ctx context.Context) (string, error) {
		return c.deleteAlibabaInstance(ctx, region, id)
	}, nil
}

func (c alibabaDeletionOperator) prepareAlibabaPreservedDisks(ctx context.Context, region, id string) (provider.PreservedDeletionDisks, error) {
	instance, err := c.describeAlibabaInstance(ctx, region, id)
	if err != nil {
		return provider.PreservedDeletionDisks{}, err
	}
	blocked := &provider.Failure{Kind: provider.DeletionBlocked}
	if instance.Status != "Stopped" || instance.InstanceChargeType != "PostPaid" || !resourceID.MatchString(instance.ZoneId) ||
		instance.OperationLocks.LockReason == nil || len(instance.OperationLocks.LockReason) != 0 {
		return provider.PreservedDeletionDisks{}, blocked
	}
	disks, err := c.describeAlibabaDisks(ctx, region, url.Values{"InstanceId": {id}})
	if err != nil {
		return provider.PreservedDeletionDisks{}, err
	}
	if len(disks) == 0 || len(disks) > pageSize {
		return provider.PreservedDeletionDisks{}, blocked
	}
	plan := provider.PreservedDeletionDisks{Zone: instance.ZoneId, IDs: make([]string, 0, len(disks))}
	seen := make(map[string]struct{}, len(disks))
	roots := 0
	for _, disk := range disks {
		if _, exists := seen[disk.DiskId]; exists {
			return provider.PreservedDeletionDisks{}, blocked
		}
		seen[disk.DiskId] = struct{}{}
		if !strings.HasPrefix(disk.DiskId, "d-") || len(disk.DiskId) <= 2 || !resourceID.MatchString(disk.DiskId) ||
			disk.RegionId != region || disk.ZoneId != instance.ZoneId || disk.Status != "In_use" ||
			!disk.cloudDisk() || !disk.retained() || disk.MultiAttach != "Disabled" || !slices.Equal(disk.hosts(), []string{id}) {
			return provider.PreservedDeletionDisks{}, blocked
		}
		switch disk.Type {
		case "system":
			roots++
		case "data":
		default:
			return provider.PreservedDeletionDisks{}, blocked
		}
		plan.IDs = append(plan.IDs, disk.DiskId)
	}
	if roots != 1 {
		return provider.PreservedDeletionDisks{}, blocked
	}
	status, err := c.readAlibabaInstanceStatus(ctx, region, id)
	if err != nil {
		return provider.PreservedDeletionDisks{}, err
	}
	if status != "Stopped" {
		return provider.PreservedDeletionDisks{}, blocked
	}
	slices.Sort(plan.IDs)
	return plan, nil
}

func (c alibabaDeletionOperator) ObservePreservingDeletion(ctx context.Context, scope provider.Scope, id, _ string, plan provider.PreservedDeletionDisks) (provider.ActionResult, error) {
	if err := c.checkInstanceScope(scope, id); err != nil {
		return "", err
	}
	if !resourceID.MatchString(plan.Zone) || len(plan.IDs) == 0 || len(plan.IDs) > pageSize {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	wanted := make(map[string]bool, len(plan.IDs))
	for _, id := range plan.IDs {
		if !strings.HasPrefix(id, "d-") || len(id) <= 2 || !resourceID.MatchString(id) || wanted[id] {
			return "", &provider.Failure{Kind: provider.InvalidResponse}
		}
		wanted[id] = true
	}
	absent, err := c.alibabaInstanceAbsent(ctx, scope.Region, id)
	if err != nil || !absent {
		return provider.ActionPending, err
	}
	ids, err := json.Marshal(plan.IDs)
	if err != nil {
		return "", err
	}
	disks, err := c.describeAlibabaDisks(ctx, scope.Region, url.Values{"DiskIds": {string(ids)}})
	if err != nil {
		return "", err
	}
	ready := 0
	for _, disk := range disks {
		if !wanted[disk.DiskId] || disk.RegionId != scope.Region || disk.ZoneId != plan.Zone || !disk.cloudDisk() || disk.Status == "" {
			return "", &provider.Failure{Kind: provider.InvalidResponse}
		}
		delete(wanted, disk.DiskId)
		if disk.Status == "Available" && disk.DiskChargeType == "PostPaid" && disk.MultiAttach == "Disabled" && len(disk.hosts()) == 0 {
			ready++
		}
	}
	if ready != len(plan.IDs) {
		return provider.ActionPending, nil
	}
	return provider.ActionSucceeded, nil
}
