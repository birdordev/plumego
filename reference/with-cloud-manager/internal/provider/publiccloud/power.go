package publiccloud

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"with-cloud-manager/internal/provider"
)

func (c *Client) checkInstanceScope(scope provider.Scope, id string) error {
	if scope.Provider != c.name || scope.RemoteIdentity != c.identity {
		return &provider.Failure{Kind: provider.Unauthorized}
	}
	if scope.Kind != provider.Instance || !slices.Contains(c.profile.Regions, scope.Region) || !resourceID.MatchString(id) {
		return &provider.Failure{Kind: provider.Unsupported}
	}
	switch c.name {
	case provider.TencentCVM:
		if strings.HasPrefix(id, "ins-") && len(id) > len("ins-") {
			return nil
		}
	case provider.AlibabaECS:
		if strings.HasPrefix(id, "i-") && len(id) > len("i-") {
			return nil
		}
	case provider.HuaweiECS:
		if huaweiResourceID.MatchString(id) {
			return nil
		}
	}
	return &provider.Failure{Kind: provider.Unsupported}
}

func (c *Client) Observe(ctx context.Context, scope provider.Scope, id string) (provider.Object, error) {
	switch scope.Kind {
	case provider.LoadBalancer:
		return c.observeLoadBalancer(ctx, scope, id)
	case provider.KubernetesCluster:
		return c.observeCluster(ctx, scope, id)
	case provider.CacheInstance:
		return c.observeCache(ctx, scope, id)
	case provider.DatabaseInstance:
		return c.observeDatabase(ctx, scope, id)
	case provider.ObjectBucket:
		return c.observeBucket(ctx, scope, id)
	}
	client := c.observePowerWire(scope, id)
	object, err := client.observeInstance(ctx, scope, id)
	if wire := client.powerWire; wire != nil && wire.sent {
		wire.recordReadResult(object.Status)
	}
	return object, err
}

func (c *Client) observeInstance(ctx context.Context, scope provider.Scope, id string) (provider.Object, error) {
	if err := c.checkInstanceScope(scope, id); err != nil {
		return provider.Object{}, err
	}
	var object provider.Object
	var err error
	switch c.name {
	case provider.TencentCVM:
		object, err = c.observeTencentInstance(ctx, scope.Region, id)
	case provider.AlibabaECS:
		object, err = c.observeAlibabaInstance(ctx, scope.Region, id)
	case provider.HuaweiECS:
		object, err = c.observeHuaweiInstance(ctx, scope.Region, id)
	}
	if err != nil {
		return provider.Object{}, err
	}
	page := provider.Page{Objects: []provider.Object{object}}
	if object.ID != id || object.Status == "" || strings.ContainsRune(object.Name, 0) ||
		strings.ContainsRune(object.Status, 0) || page.Validate("") != nil {
		return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return object, nil
}

func (c *Client) PrepareInstancePower(ctx context.Context, scope provider.Scope, id, action string) (func(context.Context) (string, error), error) {
	_, send, err := c.PrepareObservedInstancePower(ctx, scope, id, action)
	return send, err
}

func (c *Client) PrepareObservedInstancePower(ctx context.Context, scope provider.Scope, id, action string) (provider.Object, func(context.Context) (string, error), error) {
	if err := c.checkInstanceScope(scope, id); err != nil {
		return provider.Object{}, nil, err
	}
	var enabled bool
	switch action {
	case "start", "stop":
		enabled = c.profile.AllowInstancePower
	case "reboot":
		enabled = c.profile.AllowInstanceReboot
	default:
		return provider.Object{}, nil, &provider.Failure{Kind: provider.Unsupported}
	}
	if !enabled {
		return provider.Object{}, nil, &provider.Failure{Kind: provider.PowerDisabled}
	}
	observation, err := c.observeInstance(ctx, scope, id)
	if err != nil {
		return provider.Object{}, nil, err
	}
	return observation, func(sendCtx context.Context) (string, error) {
		sender := c.writeRequestClient()
		switch c.name {
		case provider.TencentCVM:
			return sender.tencentPower(sendCtx, scope.Region, id, action)
		case provider.AlibabaECS:
			return sender.alibabaPower(sendCtx, scope.Region, id, action)
		case provider.HuaweiECS:
			return sender.huaweiPower(sendCtx, scope.Region, id, action)
		default:
			return "", &provider.Failure{Kind: provider.Unsupported}
		}
	}, nil
}

func (c *Client) ApplyInstance(ctx context.Context, scope provider.Scope, id, action string) (string, error) {
	if action == "delete" {
		send, err := c.PrepareInstanceDeletion(ctx, scope, id)
		if err != nil {
			return "", err
		}
		return send(ctx)
	}
	send, err := c.PrepareInstancePower(ctx, scope, id, action)
	if err != nil {
		return "", err
	}
	return send(ctx)
}

type tencentInstanceDisk struct{ DiskId, DiskType string }

type tencentInstanceObservation struct {
	DisableApiTermination                                           *bool
	PrivateIpAddresses                                              []string
	InstanceId, InstanceName, InstanceState                         string
	LatestOperation, LatestOperationRequestId, LatestOperationState string
	ImageId, InstanceType, InstanceChargeType                       string
	Placement                                                       struct {
		Zone      string
		ProjectId *int64
	}
	VirtualPrivateCloud struct{ VpcId, SubnetId string }
	SystemDisk          tencentInstanceDisk
	DataDisks           []tencentInstanceDisk
	SecurityGroupIds    []string
	PublicIpAddresses   []string
	Tags                []*tag
}

func (row tencentInstanceObservation) reportsPublicAddress() bool {
	return len(row.PublicIpAddresses) != 0
}

func (c *Client) observeTencentInstance(ctx context.Context, region, id string) (provider.Object, error) {
	row, err := c.describeTencentInstance(ctx, region, id)
	if err != nil {
		return provider.Object{}, err
	}
	return provider.Object{ID: row.InstanceId, Name: row.InstanceName, Status: row.InstanceState, InstanceType: row.InstanceType}, nil
}

func (c *Client) describeTencentInstance(ctx context.Context, region, id string) (tencentInstanceObservation, error) {
	row, err := c.readTencentInstance(ctx, region, id)
	if err != nil {
		return tencentInstanceObservation{}, err
	}
	if row == nil {
		return tencentInstanceObservation{}, &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	return *row, nil
}

func (c *Client) readTencentInstance(ctx context.Context, region, id string) (*tencentInstanceObservation, error) {
	body, err := json.Marshal(struct{ InstanceIds []string }{[]string{id}})
	if err != nil {
		return nil, err
	}
	var response struct {
		TotalCount  *int
		InstanceSet []tencentInstanceObservation
	}
	if err := c.tencent(ctx, "cvm", region, "DescribeInstances", tencentInstancePowerVersion, body, &response); err != nil {
		return nil, err
	}
	if response.InstanceSet == nil || response.TotalCount == nil ||
		*response.TotalCount != len(response.InstanceSet) || len(response.InstanceSet) > 1 {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	if len(response.InstanceSet) == 0 {
		return nil, nil
	}
	row := response.InstanceSet[0]
	if row.InstanceId != id {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return &row, nil
}

type alibabaInstanceObservation struct {
	InstanceId, InstanceName, RegionId, ZoneId, Status, InstanceChargeType string
	ImageId, InstanceType, SpotStrategy, StoppedMode, ResourceGroupId      string
	VpcAttributes                                                          struct {
		VpcId, VSwitchId string
		PrivateIpAddress struct{ IpAddress []string }
	}
	SecurityGroupIds   struct{ SecurityGroupId []string }
	PublicIpAddress    struct{ IpAddress []string }
	EipAddress         struct{ AllocationId, IpAddress string }
	Tags               alibabaECSTags
	DeletionProtection *bool
	OperationLocks     struct {
		LockReason []struct{ LockReason string }
	}
}

func (row alibabaInstanceObservation) reportsPublicAddress() bool {
	return len(row.PublicIpAddress.IpAddress) != 0 || row.EipAddress.AllocationId != "" || row.EipAddress.IpAddress != ""
}

func (c *Client) observeAlibabaInstance(ctx context.Context, region, id string) (provider.Object, error) {
	row, err := c.describeAlibabaInstance(ctx, region, id)
	if err != nil {
		return provider.Object{}, err
	}
	return provider.Object{ID: row.InstanceId, Name: row.InstanceName, Status: row.Status, InstanceType: row.InstanceType}, nil
}

func (c *Client) describeAlibabaInstance(ctx context.Context, region, id string) (alibabaInstanceObservation, error) {
	row, err := c.readAlibabaInstance(ctx, region, id)
	if err != nil {
		return alibabaInstanceObservation{}, err
	}
	if row == nil {
		return alibabaInstanceObservation{}, &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	return *row, nil
}

func (c *Client) readAlibabaInstance(ctx context.Context, region, id string) (*alibabaInstanceObservation, error) {
	ids, err := json.Marshal([]string{id})
	if err != nil {
		return nil, err
	}
	query := url.Values{
		"RegionId": {region}, "InstanceIds": {string(ids)}, "MaxResults": {strconv.Itoa(pageSize)},
	}
	var response struct {
		Code, NextToken string
		Instances       struct {
			Instance []alibabaInstanceObservation
		}
	}
	if err := c.alibaba(ctx, "ecs."+region+".aliyuncs.com", "DescribeInstances", alibabaInstancePowerVersion, query, &response); err != nil {
		return nil, err
	}
	if response.Code != "" {
		return nil, c.codeFailure(response.Code)
	}
	rows := response.Instances.Instance
	if rows == nil || response.NextToken != "" || len(rows) > 1 {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	if len(rows) == 0 {
		return nil, nil
	}
	row := rows[0]
	if row.RegionId != region {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if row.InstanceId != id {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return &row, nil
}

type huaweiInstanceObservation struct {
	ID, Name, Status string
	Project          string `json:"tenant_id"`
	Zone             string `json:"OS-EXT-AZ:availability_zone"`
	RootDevice       string `json:"OS-EXT-SRV-ATTR:root_device_name"`
	Locked           *bool  `json:"locked"`
	TaskState        string `json:"OS-EXT-STS:task_state"`
	Image, Flavor    struct{ ID string }
	Metadata         struct {
		VPC          string `json:"vpc_id"`
		ChargingMode string `json:"charging_mode"`
	}
	SecurityGroups []struct{ ID string } `json:"security_groups"`
	Addresses      map[string][]struct {
		Type string `json:"OS-EXT-IPS:type"`
	}
	NetworkInterfaces []struct {
		Association struct {
			PublicIP string `json:"public_ip_address"`
		}
	} `json:"network_interfaces"`
	Volumes []struct {
		ID, Device          string
		BootIndex           string          `json:"bootIndex"`
		DeleteOnTermination json.RawMessage `json:"delete_on_termination"`
	} `json:"os-extended-volumes:volumes_attached"`
}

func (row huaweiInstanceObservation) reportsPublicAddress() bool {
	for _, addresses := range row.Addresses {
		for _, address := range addresses {
			if address.Type == "floating" {
				return true
			}
		}
	}
	for _, iface := range row.NetworkInterfaces {
		if iface.Association.PublicIP != "" {
			return true
		}
	}
	return false
}

func (c *Client) observeHuaweiInstance(ctx context.Context, region, id string) (provider.Object, error) {
	row, err := c.describeHuaweiInstance(ctx, region, id)
	if err != nil {
		return provider.Object{}, err
	}
	return provider.Object{ID: row.ID, Name: row.Name, Status: row.Status, InstanceType: row.Flavor.ID, RemoteProject: row.Project}, nil
}

func (c *Client) describeHuaweiInstance(ctx context.Context, region, id string) (huaweiInstanceObservation, error) {
	u := url.URL{Scheme: "https", Host: "ecs." + region + ".myhuaweicloud.com",
		Path: "/" + huaweiInstancePowerVersion + "/" + c.profile.ProjectID + "/cloudservers/" + id}
	var response struct{ Server huaweiInstanceObservation }
	if err := c.readHuawei(ctx, u, &response); err != nil {
		return huaweiInstanceObservation{}, err
	}
	if response.Server.Project != c.profile.ProjectID {
		return huaweiInstanceObservation{}, &provider.Failure{Kind: provider.Unauthorized}
	}
	if response.Server.ID != id {
		return huaweiInstanceObservation{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return response.Server, nil
}

func (c *Client) tencentPower(ctx context.Context, region, id, action string) (string, error) {
	api := "StartInstances"
	input := struct {
		InstanceIds []string
		StopType    string `json:",omitempty"`
		StoppedMode string `json:",omitempty"`
	}{InstanceIds: []string{id}}
	switch action {
	case "stop":
		api, input.StopType, input.StoppedMode = "StopInstances", "SOFT", "KEEP_CHARGING"
	case "reboot":
		api, input.StopType = "RebootInstances", "SOFT"
	}
	body, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	var response struct{ RequestId string }
	client := c.writePowerWire(region, id, action, api, body)
	if err := client.tencent(ctx, "cvm", region, api, tencentInstancePowerVersion, body, &response); err != nil {
		return "", err
	}
	return client.completePowerWrite(response.RequestId)
}

func (c *Client) alibabaPower(ctx context.Context, region, id, action string) (string, error) {
	api := "StartInstance"
	query := url.Values{"InstanceId": {id}}
	switch action {
	case "stop":
		api = "StopInstance"
		query.Set("ForceStop", "false")
		query.Set("StoppedMode", "KeepCharging")
	case "reboot":
		api = "RebootInstance"
		query.Set("ForceStop", "false")
	}
	var response struct{ RequestId, Code string }
	client := c
	if c.powerObserver != nil {
		client = c.writePowerWire(region, id, action, api, []byte(query.Encode()))
	}
	if err := client.alibaba(ctx, "ecs."+region+".aliyuncs.com", api, alibabaInstancePowerVersion, query, &response); err != nil {
		return "", err
	}
	if response.Code != "" {
		return "", c.codeFailure(response.Code)
	}
	return client.completePowerWrite(response.RequestId)
}

func (c *Client) huaweiPower(ctx context.Context, region, id, action string) (string, error) {
	type target struct {
		ID string `json:"id"`
	}
	payload := struct {
		Servers []target `json:"servers"`
		Type    string   `json:"type,omitempty"`
	}{Servers: []target{{ID: id}}}
	operation := "os-" + action
	switch action {
	case "stop":
		payload.Type = "SOFT"
	case "reboot":
		operation, payload.Type = "reboot", "SOFT"
	}
	body, err := json.Marshal(map[string]any{operation: payload})
	if err != nil {
		return "", err
	}
	u := url.URL{Scheme: "https", Host: "ecs." + region + ".myhuaweicloud.com",
		Path: "/" + huaweiInstancePowerVersion + "/" + c.profile.ProjectID + "/cloudservers/action"}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Auth-Token", c.profile.IAMToken)
	var result struct {
		JobID string `json:"job_id"`
	}
	client := c.writePowerWire(region, id, action, operation, body)
	if err := client.request(req, &result); err != nil {
		return "", err
	}
	return client.completePowerWrite(result.JobID)
}

func operationReceipt(id string) (string, error) {
	if id == "" {
		return "", &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	return id, nil
}
