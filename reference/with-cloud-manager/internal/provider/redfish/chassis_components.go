package redfish

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"with-cloud-manager/internal/provider"
)

type chassisComponentStatus struct {
	State        string `json:"State"`
	Health       string `json:"Health"`
	HealthRollup string `json:"HealthRollup"`
}

type chassisComponent struct {
	inventoryResource
	MemberID string                 `json:"MemberId"`
	Status   chassisComponentStatus `json:"Status"`
}

type chassisSubsystem struct {
	inventoryResource
	Fans          json.RawMessage `json:"Fans"`
	PowerSupplies json.RawMessage `json:"PowerSupplies"`
}

type legacyChassisSubsystem struct {
	inventoryResource
	Fans             []chassisComponent `json:"Fans"`
	FanCount         *int               `json:"Fans@odata.count"`
	FanNext          string             `json:"Fans@odata.nextLink"`
	PowerSupplies    []chassisComponent `json:"PowerSupplies"`
	PowerSupplyCount *int               `json:"PowerSupplies@odata.count"`
	PowerSupplyNext  string             `json:"PowerSupplies@odata.nextLink"`
}

type chassisComponentCounter struct {
	read    int
	summary *provider.BareMetalComponentHealth
}

func (c *Client) readChassisComponents(ctx context.Context, chassis *url.URL, modern, legacy json.RawMessage,
	family, member, collection string, counter *chassisComponentCounter,
) error {
	root, err := c.chassisChildResource(chassis, modern, family+"Subsystem")
	if err != nil {
		return err
	}
	if root != nil {
		found, err := c.readChassisComponentCollection(ctx, root, family+"Subsystem", member, collection, counter)
		if err != nil || found {
			return err
		}
	}
	root, err = c.chassisChildResource(chassis, legacy, family)
	if err != nil || root == nil {
		return err
	}
	return c.readLegacyChassisComponents(ctx, root, family, counter)
}

func (c *Client) chassisChildResource(parent *url.URL, advertised json.RawMessage, child string) (*url.URL, error) {
	if len(advertised) == 0 || string(advertised) == "null" {
		return nil, nil
	}
	var ref link
	if json.Unmarshal(advertised, &ref) != nil {
		return nil, invalidResponse()
	}
	path, err := c.sameOriginLink(ref.ID)
	if err != nil || path.RawQuery != "" || strings.TrimSuffix(path.Path, "/") != strings.TrimSuffix(parent.Path, "/")+"/"+child {
		return nil, invalidResponse()
	}
	return path, nil
}

func (c *Client) readChassisComponentCollection(ctx context.Context, root *url.URL, family, member, collection string, counter *chassisComponentCounter) (bool, error) {
	var subsystem chassisSubsystem
	if err := c.get(ctx, root, &subsystem); err != nil {
		return false, err
	}
	if !c.inventoryResourceMatches(subsystem.inventoryResource, root, family) {
		return false, invalidResponse()
	}
	ref := subsystem.Fans
	if collection == "PowerSupplies" {
		ref = subsystem.PowerSupplies
	}
	path, err := c.chassisChildResource(root, ref, collection)
	if err != nil || path == nil {
		return false, err
	}
	members, err := c.inventoryMembers(ctx, path, member+"Collection", provider.MaxBareMetalChassisComponents-counter.read)
	if err != nil {
		return false, err
	}
	counter.startChassis(len(members))
	for _, resource := range members {
		var item chassisComponent
		if err := c.get(ctx, resource, &item); err != nil {
			return false, err
		}
		if !c.inventoryResourceMatches(item.inventoryResource, resource, member) {
			return false, invalidResponse()
		}
		counter.add(item.Status)
	}
	return true, nil
}

func (c *Client) readLegacyChassisComponents(ctx context.Context, root *url.URL, family string, counter *chassisComponentCounter) error {
	var subsystem legacyChassisSubsystem
	if err := c.get(ctx, root, &subsystem); err != nil {
		return err
	}
	if !c.inventoryResourceMatches(subsystem.inventoryResource, root, family) {
		return invalidResponse()
	}
	members, count, next := subsystem.Fans, subsystem.FanCount, subsystem.FanNext
	if family == "Power" {
		members, count, next = subsystem.PowerSupplies, subsystem.PowerSupplyCount, subsystem.PowerSupplyNext
	}
	if next != "" || (count != nil && (members == nil || *count != len(members))) || len(members) > provider.MaxBareMetalChassisComponents-counter.read {
		return invalidResponse()
	}
	if members == nil {
		return nil
	}
	counter.startChassis(len(members))
	seen := make(map[string]bool, len(members))
	for _, item := range members {
		id := strings.TrimSpace(item.MemberID)
		if id == "" || len(id) > 128 || seen[id] {
			return invalidResponse()
		}
		seen[id] = true
		counter.add(item.Status)
	}
	return nil
}

func (counter *chassisComponentCounter) startChassis(read int) {
	counter.read += read
	if counter.summary == nil {
		counter.summary = &provider.BareMetalComponentHealth{}
	}
	counter.summary.ReportingChassis++
}

func (counter *chassisComponentCounter) add(status chassisComponentStatus) {
	if status.State == "Absent" {
		return
	}
	counter.summary.Count++
	switch hardwareHealth(status.HealthRollup, status.Health) {
	case "ok":
		counter.summary.Healthy++
	case "warning":
		counter.summary.Warning++
	case "critical":
		counter.summary.Critical++
	}
}
