package redfish

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

const maxSystemManagers = 8

var protocolVersion = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$`)
var firmwareVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._+()-]{0,95}$`)
var biosReleaseDate = regexp.MustCompile(`^ \(([0-9]{1,2}/[0-9]{1,2}/[0-9]{4}|[0-9]{4}/[0-9]{1,2}/[0-9]{1,2})\)$`)
var managerType = regexp.MustCompile(`^#Manager\.v[0-9]+_[0-9]+_[0-9]+\.Manager$`)

type HardwareObservation struct {
	ServiceUUID    string   `json:"service_uuid"`
	SystemUUID     string   `json:"system_uuid"`
	RedfishVersion string   `json:"redfish_version"`
	BIOSVersion    string   `json:"bios_version,omitempty"`
	BMCFirmware    []string `json:"bmc_firmware_versions"`
	PowerState     string   `json:"power_state"`
	BootOverride   string   `json:"boot_override,omitempty"`
}

func (o HardwareObservation) VersionsValid() bool {
	if !protocolVersion.MatchString(o.RedfishVersion) || !validBIOSVersion(o.BIOSVersion) ||
		len(o.BMCFirmware) == 0 || len(o.BMCFirmware) > maxSystemManagers || !slices.IsSorted(o.BMCFirmware) {
		return false
	}
	for _, firmware := range o.BMCFirmware {
		if !firmwareVersion.MatchString(firmware) {
			return false
		}
	}
	return true
}

func validBIOSVersion(value string) bool {
	if len(value) > 96 {
		return false
	}
	if value == "" || firmwareVersion.MatchString(value) {
		return true
	}
	start := strings.LastIndex(value, " (")
	return start > 0 && firmwareVersion.MatchString(value[:start]) && biosReleaseDate.MatchString(value[start:])
}

type hardwareRoot struct {
	serviceRoot
	Version  string `json:"RedfishVersion"`
	Managers link   `json:"Managers"`
}

type managerDocument struct {
	link
	Schema   string `json:"@odata.type"`
	Kind     string `json:"ManagerType"`
	Firmware string `json:"FirmwareVersion"`
	Links    struct {
		Servers []link `json:"ManagerForServers"`
	} `json:"Links"`
}

type managerObservation struct {
	Path     string
	Kind     string
	Firmware string
}

func (c *Client) ReadHardwareObservation(parent context.Context, scope provider.Scope, id string) (HardwareObservation, error) {
	if scope.Provider != provider.Redfish || scope.RemoteIdentity != c.Identity() ||
		scope.Region != c.config.Site || scope.Kind != provider.BareMetal || !ValidUUID(id) {
		return HardwareObservation{}, &provider.Failure{Kind: provider.Unauthorized}
	}
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()

	root, systems, err := c.readHardwareRoot(ctx)
	if err != nil {
		return HardwareObservation{}, err
	}
	managers, err := relativeLink(root.Managers.ID)
	systemsPath := strings.TrimSuffix(systems, "/")
	if err != nil || managers.RawQuery != "" || systemsPath != strings.TrimSuffix(c.systems, "/") || !protocolVersion.MatchString(root.Version) {
		return HardwareObservation{}, invalidResponse()
	}
	managerCollection := strings.TrimSuffix(managers.Path, "/")
	if managerCollection == systemsPath {
		return HardwareObservation{}, invalidResponse()
	}

	resource, machine, err := c.locate(ctx, scope, id)
	if err != nil {
		return HardwareObservation{}, err
	}
	initial, err := c.observeManagers(ctx, managerCollection, resource, machine)
	if err != nil {
		return HardwareObservation{}, err
	}
	latest, err := c.readSystem(ctx, resource)
	if err != nil {
		return HardwareObservation{}, err
	}
	if latest.Type != "Physical" || !strings.EqualFold(latest.UUID, id) ||
		latest.BIOS != machine.BIOS || latest.status() != machine.status() ||
		latest.Boot.observation() != machine.Boot.observation() {
		return HardwareObservation{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	confirmed, err := c.observeManagers(ctx, managerCollection, resource, latest)
	if err != nil {
		return HardwareObservation{}, err
	}
	finalRoot, _, err := c.readHardwareRoot(ctx)
	if err != nil {
		return HardwareObservation{}, err
	}
	if !slices.Equal(initial, confirmed) || finalRoot != root {
		return HardwareObservation{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	observed := HardwareObservation{ServiceUUID: c.config.UUID, SystemUUID: id, RedfishVersion: root.Version,
		BIOSVersion: machine.BIOS, PowerState: machine.status(), BootOverride: machine.Boot.observation()}
	for _, manager := range confirmed {
		if manager.Kind == "BMC" {
			observed.BMCFirmware = append(observed.BMCFirmware, manager.Firmware)
		}
	}
	slices.Sort(observed.BMCFirmware)
	if !observed.VersionsValid() {
		return HardwareObservation{}, invalidResponse()
	}
	return observed, nil
}

func (c *Client) readHardwareRoot(ctx context.Context) (hardwareRoot, string, error) {
	var root hardwareRoot
	if err := c.get(ctx, &url.URL{Path: rootPath}, &root); err != nil {
		return hardwareRoot{}, "", err
	}
	systems, err := c.verifyServiceRoot(root.serviceRoot)
	return root, systems, err
}

func (c *Client) observeManagers(ctx context.Context, collection string, resource *url.URL, machine system) ([]managerObservation, error) {
	links := machine.Links.ManagedBy
	if len(links) == 0 || len(links) > maxSystemManagers {
		return nil, invalidResponse()
	}
	paths := make([]string, 0, len(links))
	prefix := collection + "/"
	for _, candidate := range links {
		target, err := relativeLink(candidate.ID)
		if err != nil || target.RawQuery != "" {
			return nil, invalidResponse()
		}
		path := strings.TrimSuffix(target.Path, "/")
		suffix, present := strings.CutPrefix(path, prefix)
		if !present || suffix == "" || strings.ContainsRune(suffix, '/') || slices.Contains(paths, path) {
			return nil, invalidResponse()
		}
		paths = append(paths, path)
	}
	slices.Sort(paths)
	observations := make([]managerObservation, 0, len(paths))
	for _, path := range paths {
		observed, err := c.observeManager(ctx, path, strings.TrimSuffix(resource.Path, "/"))
		if err != nil {
			return nil, err
		}
		observations = append(observations, observed)
	}
	return observations, nil
}

func (c *Client) observeManager(ctx context.Context, path, systemPath string) (managerObservation, error) {
	var manager managerDocument
	if err := c.get(ctx, &url.URL{Path: path}, &manager); err != nil {
		return managerObservation{}, err
	}
	self, err := relativeLink(manager.ID)
	if err != nil || self.RawQuery != "" || strings.TrimSuffix(self.Path, "/") != path || !managerType.MatchString(manager.Schema) {
		return managerObservation{}, invalidResponse()
	}
	if manager.Kind != "BMC" {
		return managerObservation{Path: path, Kind: manager.Kind}, nil
	}
	if len(manager.Links.Servers) == 0 || len(manager.Links.Servers) > provider.MaxPageObjects ||
		!firmwareVersion.MatchString(manager.Firmware) {
		return managerObservation{}, invalidResponse()
	}
	matches := 0
	for _, candidate := range manager.Links.Servers {
		target, err := relativeLink(candidate.ID)
		if err != nil || target.RawQuery != "" {
			return managerObservation{}, invalidResponse()
		}
		if strings.TrimSuffix(target.Path, "/") == systemPath {
			matches++
		}
	}
	if matches != 1 {
		return managerObservation{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return managerObservation{Path: path, Kind: manager.Kind, Firmware: manager.Firmware}, nil
}
