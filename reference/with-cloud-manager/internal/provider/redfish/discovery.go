package redfish

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"with-cloud-manager/internal/provider"
)

const maxCollectionPages = 64

type collection struct {
	Members []link `json:"Members"`
	Count   *int   `json:"Members@odata.count"`
	Next    string `json:"Members@odata.nextLink"`
}

type system struct {
	link
	systemHardware
	Boot               bootOverride `json:"Boot"`
	etag               string
	UUID               string          `json:"UUID"`
	Name               string          `json:"Name"`
	Type               string          `json:"SystemType"`
	Power              string          `json:"PowerState"`
	BIOS               string          `json:"BiosVersion"`
	ProcessorMembers   json.RawMessage `json:"Processors"`
	MemoryModules      json.RawMessage `json:"Memory"`
	Storage            json.RawMessage `json:"Storage"`
	EthernetInterfaces json.RawMessage `json:"EthernetInterfaces"`
	Links              struct {
		ManagedBy []link          `json:"ManagedBy"`
		Chassis   json.RawMessage `json:"Chassis"`
	} `json:"Links"`
	Actions struct {
		Reset resetAction `json:"#ComputerSystem.Reset"`
	} `json:"Actions"`
	Status struct {
		State        string          `json:"State"`
		Health       json.RawMessage `json:"Health"`
		HealthRollup json.RawMessage `json:"HealthRollup"`
	} `json:"Status"`
}

func SupportsInventory(region string, kind provider.Kind) bool {
	return (kind == provider.Region && region == "") || (kind == provider.BareMetal && siteID.MatchString(region))
}

func (c *Client) Discover(ctx context.Context, scope provider.Scope, cursor string) (provider.Page, error) {
	if scope.Provider != provider.Redfish || scope.RemoteIdentity != c.Identity() {
		return provider.Page{}, &provider.Failure{Kind: provider.Unauthorized}
	}
	if !SupportsInventory(scope.Region, scope.Kind) {
		return provider.Page{}, &provider.Failure{Kind: provider.Unsupported}
	}
	if scope.Kind == provider.BareMetal && scope.Region != c.config.Site {
		return provider.Page{}, &provider.Failure{Kind: provider.Unauthorized}
	}
	if cursor != "" {
		return provider.Page{}, &provider.Failure{Kind: provider.ExpiredCursor}
	}
	if scope.Kind == provider.Region {
		return provider.Page{Objects: []provider.Object{{ID: c.config.Site, Name: c.config.Site, Status: "available"}}}, nil
	}
	return c.readSystems(ctx)
}

func (c *Client) readSystems(ctx context.Context) (provider.Page, error) {
	var firmware firmwareInventory
	if c.config.InventoryFirmware {
		var err error
		firmware, err = c.readFirmwareInventory(ctx)
		if err != nil {
			return provider.Page{}, err
		}
	}
	var page provider.Page
	err := c.walkSystems(ctx, func(path *url.URL, machine system) error {
		details, err := machine.hardwareSummary()
		if err != nil {
			return err
		}
		if c.config.InventoryProcessors && machine.Status.State != "Absent" {
			processors, err := c.discoverProcessors(ctx, path, machine.ProcessorMembers)
			if err != nil {
				return err
			}
			if processors != nil {
				if details == nil {
					details = &provider.BareMetalDetails{}
				}
				details.Processors = processors
			}
		}
		if c.config.InventoryMemory && machine.Status.State != "Absent" {
			memory, err := c.discoverMemory(ctx, path, machine.MemoryModules)
			if err != nil {
				return err
			}
			if memory != nil {
				if details == nil {
					details = &provider.BareMetalDetails{}
				}
				details.Memory = memory
			}
		}
		if c.config.InventoryStorage && machine.Status.State != "Absent" {
			storage, err := c.discoverStorage(ctx, path, machine)
			if err != nil {
				return err
			}
			if storage != nil {
				if details == nil {
					details = &provider.BareMetalDetails{}
				}
				details.Storage = storage
			}
		}
		if c.config.InventoryNetwork && machine.Status.State != "Absent" {
			network, err := c.discoverNetwork(ctx, path, machine.EthernetInterfaces)
			if err != nil {
				return err
			}
			if network != nil {
				if details == nil {
					details = &provider.BareMetalDetails{}
				}
				details.Network = network
			}
		}
		if c.config.InventoryFirmware && machine.Status.State != "Absent" {
			versions, err := c.discoverFirmware(ctx, firmware, path, machine)
			if err != nil {
				return err
			}
			if versions != nil {
				if details == nil {
					details = &provider.BareMetalDetails{}
				}
				details.Firmware = versions
			}
		}
		if (c.config.InventoryChassisHealth || c.config.InventoryChassisTemperature) && machine.Status.State != "Absent" {
			chassis, err := c.discoverChassisHealth(ctx, path, machine)
			if err != nil {
				return err
			}
			if chassis != nil {
				if details == nil {
					details = &provider.BareMetalDetails{}
				}
				details.ChassisHealth = chassis
			}
		}
		page.Objects = append(page.Objects, provider.Object{ID: strings.ToLower(machine.UUID), Name: machine.Name, Status: machine.status(), BareMetal: details})
		return nil
	})
	if err != nil {
		return provider.Page{}, err
	}
	return page, page.Validate("")
}

func (c *Client) walkSystems(ctx context.Context, observe func(*url.URL, system) error) error {
	target := &url.URL{Path: c.systems}
	collectionPath := strings.TrimSuffix(c.systems, "/")
	pages := map[string]bool{}
	members := map[string]bool{}
	ids := map[string]bool{}
	expected := -1
	for {
		key := target.RawQuery
		if pages[key] || len(pages) >= maxCollectionPages {
			return invalidResponse()
		}
		pages[key] = true
		var list collection
		if err := c.get(ctx, target, &list); err != nil {
			return err
		}
		if list.Count == nil || list.Members == nil || len(members)+len(list.Members) > provider.MaxPageObjects {
			return invalidResponse()
		}
		if list.Count != nil {
			if *list.Count < 0 || *list.Count > provider.MaxPageObjects || (expected >= 0 && *list.Count != expected) {
				return invalidResponse()
			}
			expected = *list.Count
		}
		for _, member := range list.Members {
			resource, err := c.sameOriginLink(member.ID)
			if err != nil || resource.RawQuery != "" {
				return invalidResponse()
			}
			path := strings.TrimSuffix(resource.Path, "/")
			if path == collectionPath || members[path] {
				return invalidResponse()
			}
			members[path] = true
			machine, err := c.readSystem(ctx, resource)
			if err != nil {
				return err
			}
			if machine.isUnpopulatedSlot() {
				continue
			}
			switch machine.Type {
			case "Physical":
			case "Virtual", "PhysicallyPartitioned", "VirtuallyPartitioned", "Composed", "OS", "DPU":
				continue
			default:
				return invalidResponse()
			}
			id := strings.ToLower(machine.UUID)
			if !ValidUUID(id) || ids[id] || machine.Name == "" || strings.ContainsRune(machine.Name, 0) {
				return invalidResponse()
			}
			ids[id] = true
			if err := observe(resource, machine); err != nil {
				return err
			}
		}
		if list.Next == "" {
			if expected >= 0 && expected != len(members) {
				return invalidResponse()
			}
			return nil
		}
		next, err := c.nextCollectionPage(list.Next, collectionPath)
		if err != nil {
			return err
		}
		target = next
	}
}

func (c *Client) nextCollectionPage(value, collectionPath string) (*url.URL, error) {
	target, err := c.sameOriginLink(value)
	if err != nil || target.RawQuery == "" || strings.TrimSuffix(target.Path, "/") != collectionPath {
		return nil, invalidResponse()
	}
	return target, nil
}

func (s system) isUnpopulatedSlot() bool {
	return s.Status.State == "Absent" && (s.Type == "" || s.Type == "Physical") && (s.UUID == "" || s.UUID == zeroUUID)
}

func (s system) status() string {
	if s.Status.State == "Absent" || s.Status.State == "Disabled" {
		return strings.ToLower(s.Status.State)
	}
	switch s.Power {
	case "On":
		return "on"
	case "Off":
		return "off"
	case "PoweringOn":
		return "powering_on"
	case "PoweringOff":
		return "powering_off"
	default:
		return "unknown"
	}
}
