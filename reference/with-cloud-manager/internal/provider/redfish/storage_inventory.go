package redfish

import (
	"context"
	"encoding/json"
	"math"
	"net/url"
	"strings"

	"with-cloud-manager/internal/provider"
)

type storageResource struct {
	link
	Type string `json:"@odata.type"`
}

type storageCollection struct {
	storageResource
	collection
}

type storageSubsystem struct {
	storageResource
	Drives []link `json:"Drives"`
	Count  *int   `json:"Drives@odata.count"`
	Next   string `json:"Drives@odata.nextLink"`
}

type physicalDrive struct {
	storageResource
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
	fragments, err := c.storageMembers(ctx, root)
	if err != nil {
		return nil, err
	}
	chassis, err := c.storageChassis(machine.Links.Chassis)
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
			if !c.storageResourceMatches(drive.storageResource, path, "Drive") {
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

func (c *Client) storageMembers(ctx context.Context, root *url.URL) ([]*url.URL, error) {
	target := root
	base := strings.TrimSuffix(root.Path, "/")
	pages := make(map[string]bool)
	seen := make(map[string]bool)
	var members []*url.URL
	total := -1
	for range maxCollectionPages {
		if pages[target.RawQuery] {
			return nil, invalidResponse()
		}
		pages[target.RawQuery] = true
		var list storageCollection
		if err := c.get(ctx, target, &list); err != nil {
			return nil, err
		}
		if !c.storageResourceMatches(list.storageResource, target, "StorageCollection") ||
			list.Members == nil || list.Count == nil || *list.Count < 0 || *list.Count > provider.MaxBareMetalStorageSubsystems ||
			(total >= 0 && total != *list.Count) || len(members)+len(list.Members) > *list.Count {
			return nil, invalidResponse()
		}
		total = *list.Count
		for _, member := range list.Members {
			path, err := c.sameOriginLink(member.ID)
			if err != nil || path.RawQuery != "" || !storageChild(path.Path, base) {
				return nil, invalidResponse()
			}
			id := strings.TrimSuffix(path.Path, "/")
			if seen[id] {
				return nil, invalidResponse()
			}
			seen[id] = true
			members = append(members, path)
		}
		if list.Next == "" {
			if len(members) != total {
				return nil, invalidResponse()
			}
			return members, nil
		}
		next, err := c.nextCollectionPage(list.Next, base)
		if err != nil {
			return nil, err
		}
		target = next
	}
	return nil, invalidResponse()
}

func (c *Client) storageDrives(ctx context.Context, target *url.URL) ([]link, error) {
	var subsystem storageSubsystem
	if err := c.get(ctx, target, &subsystem); err != nil {
		return nil, err
	}
	if !c.storageResourceMatches(subsystem.storageResource, target, "Storage") || subsystem.Next != "" ||
		subsystem.Drives == nil || len(subsystem.Drives) > provider.MaxBareMetalDrives ||
		(subsystem.Count != nil && *subsystem.Count != len(subsystem.Drives)) {
		return nil, invalidResponse()
	}
	return subsystem.Drives, nil
}

func (c *Client) storageChassis(raw json.RawMessage) (map[string]bool, error) {
	var chassis []link
	if len(raw) != 0 && json.Unmarshal(raw, &chassis) != nil {
		return nil, invalidResponse()
	}
	parents := make(map[string]bool, len(chassis))
	for _, ref := range chassis {
		path, err := c.sameOriginLink(ref.ID)
		if err != nil || path.RawQuery != "" || !storageChild(path.Path, rootPath+"Chassis") {
			return nil, invalidResponse()
		}
		parents[strings.TrimSuffix(path.Path, "/")] = true
	}
	return parents, nil
}

func (c *Client) storageResourceMatches(resource storageResource, target *url.URL, kind string) bool {
	ref, err := c.sameOriginLink(resource.ID)
	return err == nil && (ref.RawQuery == "" || ref.RawQuery == target.RawQuery) &&
		strings.TrimSuffix(ref.Path, "/") == strings.TrimSuffix(target.Path, "/") &&
		strings.HasPrefix(resource.Type, "#"+kind+".") && strings.HasSuffix(resource.Type, "."+kind)
}

func storageDrivePath(path, subsystem string, chassis map[string]bool) bool {
	index := strings.LastIndex(path, "/Drives/")
	return index >= 0 && storageChild(path, path[:index]+"/Drives") &&
		(path[:index] == strings.TrimSuffix(subsystem, "/") || chassis[path[:index]])
}

func storageChild(path, parent string) bool {
	child, ok := strings.CutPrefix(strings.TrimSuffix(path, "/"), parent+"/")
	return ok && child != "" && !strings.Contains(child, "/")
}
