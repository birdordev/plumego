package redfish

import (
	"context"
	"net/url"
	"slices"
	"strings"

	"with-cloud-manager/internal/provider"
)

type firmwareInventory struct {
	protocol string
	managers string
}

func (c *Client) readFirmwareInventory(ctx context.Context) (firmwareInventory, error) {
	root, systems, err := c.readHardwareRoot(ctx)
	if err != nil {
		return firmwareInventory{}, err
	}
	systemsPath := strings.TrimSuffix(systems, "/")
	if systemsPath != strings.TrimSuffix(c.systems, "/") ||
		(root.Version != "" && !provider.ValidRedfishProtocolVersion(root.Version)) {
		return firmwareInventory{}, invalidResponse()
	}
	result := firmwareInventory{protocol: root.Version}
	if root.Managers.ID != "" {
		target, err := c.sameOriginLink(root.Managers.ID)
		if err != nil || target.RawQuery != "" || strings.TrimSuffix(target.Path, "/") == systemsPath {
			return firmwareInventory{}, invalidResponse()
		}
		result.managers = strings.TrimSuffix(target.Path, "/")
	}
	return result, nil
}

func (c *Client) discoverFirmware(ctx context.Context, discovery firmwareInventory, path *url.URL, machine system) (*provider.BareMetalFirmware, error) {
	summary := provider.BareMetalFirmware{RedfishVersion: discovery.protocol, BIOSVersion: machine.BIOS}
	if len(machine.Links.ManagedBy) != 0 {
		if discovery.managers == "" {
			return nil, invalidResponse()
		}
		managers, err := c.observeManagers(ctx, discovery.managers, path, machine)
		if err != nil {
			return nil, err
		}
		summary.BMCFirmware = managerVersions(managers)
	}
	if summary.RedfishVersion == "" && summary.BIOSVersion == "" && len(summary.BMCFirmware) == 0 {
		return nil, nil
	}
	if !summary.Valid() {
		return nil, invalidResponse()
	}
	return &summary, nil
}

func managerVersions(managers []managerObservation) []string {
	var versions []string
	for _, manager := range managers {
		if manager.Kind == "BMC" {
			versions = append(versions, manager.Firmware)
		}
	}
	slices.Sort(versions)
	return versions
}
