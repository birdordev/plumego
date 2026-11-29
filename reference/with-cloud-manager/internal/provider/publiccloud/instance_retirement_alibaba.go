package publiccloud

import (
	"context"
	"encoding/json"
	"net/url"

	"with-cloud-manager/internal/provider"
)

func (c *Client) checkAlibabaRetirement(ctx context.Context, region string, target provider.InstanceRetirement) error {
	row, err := c.readAlibabaInstance(ctx, region, target.InstanceID)
	if err != nil {
		return err
	}
	blocked := &provider.Failure{Kind: provider.DeletionBlocked}
	if row == nil || row.Status != "Stopped" || row.InstanceChargeType != "PostPaid" || row.ZoneId == "" ||
		row.OperationLocks.LockReason == nil || len(row.OperationLocks.LockReason) != 0 ||
		row.DeletionProtection == nil || *row.DeletionProtection {
		return blocked
	}
	disks, err := c.describeAlibabaDisks(ctx, region, url.Values{"InstanceId": {target.InstanceID}})
	if err != nil {
		return err
	}
	if len(disks) != 1 {
		return blocked
	}
	disk := disks[0]
	hosts := disk.hosts()
	if disk.DiskId != target.SystemDiskID || disk.RegionId != region || disk.ZoneId != row.ZoneId ||
		disk.Type != "system" || disk.Status != "In_use" || !disk.cloudDisk() || disk.MultiAttach != "Disabled" ||
		disk.DeleteWithInstance == nil || !*disk.DeleteWithInstance || disk.DeleteAutoSnapshot == nil || *disk.DeleteAutoSnapshot ||
		len(hosts) != 1 || hosts[0] != target.InstanceID {
		return blocked
	}
	status, err := c.readAlibabaInstanceStatus(ctx, region, target.InstanceID)
	if err != nil {
		return err
	}
	if status != "Stopped" {
		return blocked
	}
	return nil
}

func (c *Client) observeAlibabaRetirement(ctx context.Context, region string, target provider.InstanceRetirement) (provider.ActionResult, error) {
	absent, err := c.alibabaInstanceAbsent(ctx, region, target.InstanceID)
	if err != nil || !absent {
		return provider.ActionPending, err
	}
	ids, err := json.Marshal([]string{target.SystemDiskID})
	if err != nil {
		return "", err
	}
	disks, err := c.describeAlibabaDisks(ctx, region, url.Values{"DiskIds": {string(ids)}})
	if err != nil {
		return "", err
	}
	if len(disks) == 0 {
		return provider.ActionSucceeded, nil
	}
	if len(disks) != 1 || disks[0].DiskId != target.SystemDiskID || disks[0].RegionId != region || disks[0].Status == "" {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	return provider.ActionPending, nil
}

func (c *Client) alibabaInstanceAbsent(ctx context.Context, region, id string) (bool, error) {
	row, err := c.readAlibabaInstance(ctx, region, id)
	if err != nil || row != nil {
		return false, err
	}
	status, err := c.readAlibabaInstanceStatus(ctx, region, id)
	return status == "", err
}

func (c *Client) readAlibabaInstanceStatus(ctx context.Context, region, id string) (string, error) {
	query := url.Values{"RegionId": {region}, "InstanceId.1": {id}, "PageNumber": {"1"}, "PageSize": {"10"}}
	var response struct {
		Code, NextToken      string
		TotalCount           *int
		PageNumber, PageSize int
		InstanceStatuses     struct {
			InstanceStatus []struct{ InstanceId, Status string }
		}
	}
	if err := c.alibaba(ctx, "ecs."+region+".aliyuncs.com", "DescribeInstanceStatus", "2014-05-26", query, &response); err != nil {
		return "", err
	}
	if response.Code != "" {
		return "", c.codeFailure(response.Code)
	}
	rows := response.InstanceStatuses.InstanceStatus
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if rows == nil || len(rows) > 1 || response.TotalCount == nil || *response.TotalCount != len(rows) ||
		response.PageNumber != 1 || response.PageSize < 1 || response.PageSize > 50 || response.NextToken != "" {
		return "", invalid
	}
	if len(rows) == 0 {
		return "", nil
	}
	if rows[0].InstanceId != id || rows[0].Status == "" {
		return "", invalid
	}
	return rows[0].Status, nil
}
