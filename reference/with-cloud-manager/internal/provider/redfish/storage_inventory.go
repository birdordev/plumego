package redfish

import (
	"context"
	"encoding/json"
	"math"
	"net/url"
	"strings"

	"with-cloud-manager/internal/provider"
)

type storageSubsystem struct {
	inventoryResource
	Drives []link `json:"Drives"`
	Count  *int   `json:"Drives@odata.count"`
	Next   string `json:"Drives@odata.nextLink"`
}

type physicalDrive struct {
	inventoryResource
	Capacity *uint64 `json:"CapacityBytes"`
	Status   struct {
		State  string `json:"State"`
		Health string `json:"Health"`
	} `json:"Status"`
}

func (c *Client) discoverStorage(ctx context.Context, systemPath *url.URL, machine system) (*provider.BareMetalStorage, error) {
	if len(machine.Storage) == 0 || string(machine.Storage) == "null" {
		return nil, nil
	}
	var collectionRef link
	if json.Unmarshal(machine.Storage, &collectionRef) != nil {
		return nil, invalidResponse()
	}
	root, err := c.sameOriginLink(collectionRef.ID)
	if err != nil || root.RawQuery != "" || strings.TrimSuffix(root.Path, "/") != strings.TrimSuffix(systemPath.Path, "/")+"/Storage" {
		return nil, invalidResponse()
	}
	fragments, err := c.inventoryMembers(ctx, root, "StorageCollection", provider.MaxBareMetalStorageSubsystems)
	if err != nil {
		return nil, err
	}
	chassis, err := c.linkedSystemChassis(machine.Links.Chassis)
	if err != nil {
		return nil, err
	}
	summary := &provider.BareMetalStorage{SubsystemCount: len(fragments)}
	seen := make(map[string]bool)
	var capacity uint64
	completeCapacity := true
	for _, target := range fragments {
		drives, err := c.storageDrives(ctx, target)
		if err != nil {
			return nil, err
		}
		for _, driveRef := range drives {
			path, err := c.sameOriginLink(driveRef.ID)
			if err != nil || path.RawQuery != "" || !storageDrivePath(path.Path, target.Path, chassis) {
				return nil, invalidResponse()
			}
			key := strings.TrimSuffix(path.Path, "/")
			if seen[key] {
				continue
			}
			if len(seen) >= provider.MaxBareMetalDrives {
				return nil, invalidResponse()
			}
			seen[key] = true
			var drive physicalDrive
			if err := c.get(ctx, path, &drive); err != nil {
				return nil, err
			}
			if !c.inventoryResourceMatches(drive.inventoryResource, path, "Drive") {
				return nil, invalidResponse()
			}
			if drive.Status.State == "Absent" {
				continue
			}
			summary.DriveCount++
			switch hardwareHealth("", drive.Status.Health) {
			case "ok":
				summary.HealthyDrives++
			case "warning":
				summary.WarningDrives++
			case "critical":
				summary.CriticalDrives++
			}
			if drive.Capacity == nil {
				completeCapacity = false
			} else if capacity > math.MaxUint64-*drive.Capacity {
				return nil, invalidResponse()
			} else {
				capacity += *drive.Capacity
			}
		}
	}
	if completeCapacity {
		summary.RawCapacityBytes = &capacity
	}
	return summary, nil
}

func (c *Client) storageDrives(ctx context.Context, target *url.URL) ([]link, error) {
	var subsystem storageSubsystem
	if err := c.get(ctx, target, &subsystem); err != nil {
		return nil, err
	}
	if !c.inventoryResourceMatches(subsystem.inventoryResource, target, "Storage") || subsystem.Next != "" ||
		subsystem.Drives == nil || len(subsystem.Drives) > provider.MaxBareMetalDrives ||
		(subsystem.Count != nil && *subsystem.Count != len(subsystem.Drives)) {
		return nil, invalidResponse()
	}
	return subsystem.Drives, nil
}

func storageDrivePath(path, subsystem string, chassis map[string]*url.URL) bool {
	index := strings.LastIndex(path, "/Drives/")
	return index >= 0 && inventoryChild(path, path[:index]+"/Drives") &&
		(path[:index] == strings.TrimSuffix(subsystem, "/") || chassis[path[:index]] != nil)
}
