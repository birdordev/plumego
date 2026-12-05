package publiccloud

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"

	"with-cloud-manager/internal/provider"
)

func (c *Client) PrepareInstanceDeletion(ctx context.Context, scope provider.Scope, id string) (func(context.Context) (string, error), error) {
	if c.name == provider.AlibabaECS {
		_, send, err := (alibabaDeletionOperator{c}).PreparePreservingDeletion(ctx, scope, id)
		return send, err
	}
	if c.name == provider.HuaweiECS {
		_, send, err := (huaweiOperator{rebootObserver{c}}).PreparePreservingDeletion(ctx, scope, id)
		return send, err
	}
	return nil, &provider.Failure{Kind: provider.Unsupported}
}

func (c *Client) deleteAlibabaInstance(ctx context.Context, region, id string) (string, error) {
	query := url.Values{"InstanceId": {id}, "Force": {"false"}, "TerminateSubscription": {"false"}}
	var response struct{ RequestId, Code string }
	if err := c.writeRequestClient().alibaba(ctx, "ecs."+region+".aliyuncs.com", "DeleteInstance", "2014-05-26", query, &response); err != nil {
		return "", err
	}
	if response.Code != "" {
		return "", c.codeFailure(response.Code)
	}
	return operationReceipt(response.RequestId)
}

func (c *Client) prepareHuaweiPreservedDisks(ctx context.Context, region, id string) (provider.PreservedDeletionDisks, error) {
	instance, err := c.describeHuaweiInstance(ctx, region, id)
	if err != nil {
		return provider.PreservedDeletionDisks{}, err
	}
	blocked := &provider.Failure{Kind: provider.DeletionBlocked}
	if instance.Status != "SHUTOFF" || instance.Locked == nil || *instance.Locked || instance.Volumes == nil ||
		instance.Metadata.ChargingMode != "0" || instance.TaskState != "" || len(instance.Zone) > 128 ||
		!regionID.MatchString(instance.Zone) || len(instance.Volumes) > 100 {
		return provider.PreservedDeletionDisks{}, blocked
	}
	plan := provider.PreservedDeletionDisks{Zone: instance.Zone, IDs: make([]string, 0, len(instance.Volumes))}
	devices := make(map[string]string, len(instance.Volumes))
	for _, disk := range instance.Volumes {
		if !huaweiResourceID.MatchString(disk.ID) || disk.BootIndex != "-1" || disk.Device == "" ||
			disk.Device == instance.RootDevice || !huaweiRetainsVolume(disk.DeleteOnTermination) || devices[disk.ID] != "" {
			return provider.PreservedDeletionDisks{}, blocked
		}
		devices[disk.ID] = disk.Device
		plan.IDs = append(plan.IDs, disk.ID)
	}
	if err := c.checkHuaweiVolumeAttachments(ctx, region, id, devices); err != nil {
		return provider.PreservedDeletionDisks{}, err
	}
	slices.Sort(plan.IDs)
	return plan, nil
}

func (c *Client) checkHuaweiVolumeAttachments(ctx context.Context, region, id string, devices map[string]string) error {
	blocked := &provider.Failure{Kind: provider.DeletionBlocked}
	u := url.URL{Scheme: "https", Host: "ecs." + region + ".myhuaweicloud.com",
		Path: "/v1/" + c.profile.ProjectID + "/cloudservers/" + id + "/os-volume_attachments"}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	req.Header.Set("X-Auth-Token", c.profile.IAMToken)
	var response struct {
		VolumeAttachments []struct{ ID, ServerID, VolumeID, Device string }
	}
	if err := c.request(req, &response); err != nil {
		return err
	}
	if response.VolumeAttachments == nil || len(response.VolumeAttachments) != len(devices) {
		return blocked
	}
	for _, attachment := range response.VolumeAttachments {
		if attachment.ServerID != id || attachment.ID != attachment.VolumeID ||
			attachment.Device == "" || devices[attachment.VolumeID] != attachment.Device {
			return blocked
		}
		delete(devices, attachment.VolumeID)
	}
	return nil
}

func (c *Client) deleteHuaweiInstance(ctx context.Context, region, id string) (string, error) {
	type server struct {
		ID string `json:"id"`
	}
	payload := struct {
		Servers        []server `json:"servers"`
		DeleteVolume   bool     `json:"delete_volume"`
		DeletePublicIP bool     `json:"delete_publicip"`
	}{Servers: []server{{ID: id}}}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	u := url.URL{Scheme: "https", Host: "ecs." + region + ".myhuaweicloud.com",
		Path: "/v1/" + c.profile.ProjectID + "/cloudservers/delete"}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Auth-Token", c.profile.IAMToken)
	var response struct {
		JobID string `json:"job_id"`
	}
	if err := c.writeRequestClient().request(req, &response, http.StatusAccepted); err != nil {
		return "", err
	}
	return operationReceipt(response.JobID)
}

type huaweiOperator struct{ rebootObserver }

func (c huaweiOperator) PreparePreservingDeletion(ctx context.Context, scope provider.Scope, id string) (provider.PreservedDeletionDisks, func(context.Context) (string, error), error) {
	if err := c.checkInstanceScope(scope, id); err != nil {
		return provider.PreservedDeletionDisks{}, nil, err
	}
	if !c.profile.AllowInstanceDelete {
		return provider.PreservedDeletionDisks{}, nil, &provider.Failure{Kind: provider.DeletionDisabled}
	}
	plan, err := c.prepareHuaweiPreservedDisks(ctx, scope.Region, id)
	if err != nil {
		return provider.PreservedDeletionDisks{}, nil, err
	}
	return plan, func(ctx context.Context) (string, error) {
		return c.deleteHuaweiInstance(ctx, scope.Region, id)
	}, nil
}

func (c huaweiOperator) ObservePreservingDeletion(ctx context.Context, scope provider.Scope, id, receipt string, plan provider.PreservedDeletionDisks) (provider.ActionResult, error) {
	if !regionID.MatchString(plan.Zone) || plan.IDs == nil || len(plan.IDs) > 100 {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	result, err := c.ObserveDeletion(ctx, scope, id, receipt)
	if err != nil || result != provider.ActionSucceeded {
		return result, err
	}
	for i, diskID := range plan.IDs {
		if !huaweiResourceID.MatchString(diskID) || (i > 0 && plan.IDs[i-1] >= diskID) {
			return "", &provider.Failure{Kind: provider.InvalidResponse}
		}
		disk, err := c.describeHuaweiDisk(ctx, scope.Region, diskID)
		if err != nil {
			return "", err
		}
		if disk.Zone != plan.Zone {
			return "", &provider.Failure{Kind: provider.InvalidResponse}
		}
		if !huaweiDeletionDiskRetained(disk, id) {
			return provider.ActionPending, nil
		}
	}
	return provider.ActionSucceeded, nil
}

func huaweiDeletionDiskRetained(disk huaweiDiskObservation, instanceID string) bool {
	if len(disk.Attachments) == 0 {
		return disk.Status == "available"
	}
	if disk.Status != "in-use" || disk.Multiattach == nil || !*disk.Multiattach {
		return false
	}
	servers := make(map[string]struct{}, len(disk.Attachments))
	for _, attached := range disk.Attachments {
		if attached.VolumeID != disk.ID || attached.ServerID == instanceID || !huaweiResourceID.MatchString(attached.ServerID) {
			return false
		}
		servers[attached.ServerID] = struct{}{}
	}
	return len(servers) == len(disk.Attachments)
}

func (c huaweiOperator) ObserveDeletion(ctx context.Context, scope provider.Scope, id, receipt string) (provider.ActionResult, error) {
	if err := c.checkInstanceScope(scope, id); err != nil {
		return "", err
	}
	if !resourceID.MatchString(receipt) {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	return c.observeHuaweiJob(ctx, scope.Region, id, receipt, "deleteVMs", "deleteVM")
}
