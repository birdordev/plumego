package commands

import (
	"context"
	"encoding/hex"
	"errors"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

var errHybridEvidence = errors.New("incomplete, stale, or mismatched hybrid evidence")

func (r hybridReader) check(ctx context.Context, scenario hybridCase) (hybridReading, error) {
	now := time.Now().UTC()
	var result hybridReading
	var err error
	switch scenario.Source {
	case "connector":
		result, err = r.connector(ctx, scenario, now)
	case "public-cloud":
		result, err = r.publicCloud(ctx, scenario, now)
	case "redfish":
		result, err = r.redfish(ctx, scenario, now)
	default:
		err = errHybridManifest
	}
	if err == nil && !result.meets(scenario) {
		err = errHybridEvidence
	}
	if err == nil && r.roster != nil && scenario.Source == "public-cloud" && result.Measured != result.Items {
		err = errHybridEvidence
	}
	if err == nil && r.approvedRoster != "" && (scenario.Name == r.roster.caseFleet || scenario.Name == r.roster.caseNodes) && result.RosterSHA256 != r.approvedRoster {
		err = errors.New("joint site node roster changed")
	}
	return result, err
}

func (c hybridCase) fresh(now, observed time.Time) bool {
	age := now.Sub(observed)
	return !observed.IsZero() && age >= -30*time.Second && age <= time.Duration(c.MaxAgeSeconds)*time.Second
}

func (r hybridReader) connector(ctx context.Context, scenario hybridCase, now time.Time) (hybridReading, error) {
	var result hybridReading
	var snapshot localruntime.Snapshot
	if err := r.get(ctx, r.project.JoinPath("local-connectors", url.PathEscape(scenario.Connector)), &snapshot); err != nil {
		return result, err
	}
	if snapshot.ID != scenario.Connector || snapshot.Status != "online" || snapshot.ObservedAt == nil ||
		snapshot.LastSeenAt == nil || len(snapshot.Resources) > localruntime.MaxResources ||
		!scenario.fresh(now, *snapshot.ObservedAt) || now.Sub(*snapshot.LastSeenAt) > 90*time.Second || snapshot.LastSeenAt.After(now.Add(30*time.Second)) {
		return result, errHybridEvidence
	}
	if scenario.ResourceKind == localruntime.FleetKind {
		if r.roster == nil {
			return result, errHybridManifest
		}
		return r.roster.fleetRoster(scenario, snapshot.Resources, now, *snapshot.ObservedAt)
	}
	var identities map[string]string
	var cluster bool
	if r.roster != nil && scenario.Name == r.roster.caseNodes {
		identities = make(map[string]string, len(r.roster.nodes))
	}
	result.OldestObservation = *snapshot.ObservedAt
	seen := make(map[string]bool, len(snapshot.Resources))
	for _, resource := range snapshot.Resources {
		if identities != nil && resource.Kind == "kubernetes-cluster" {
			if cluster || resource.ID != r.roster.kubeID || resource.Parent != "" ||
				resource.State != "running" || resource.Runtime != r.roster.version {
				return result, errHybridEvidence
			}
			cluster = true
		}
		if resource.Kind != scenario.ResourceKind || scenario.SystemUUID != "" && resource.ID != "linux-host:"+scenario.SystemUUID {
			continue
		}
		if resource.ID == "" || seen[resource.ID] || resource.CPU < 0 || resource.CPU > math.MaxInt64/1000 ||
			resource.CPUMilli < 0 || resource.MemoryBytes < 0 || resource.DiskBytes < 0 {
			return result, errHybridEvidence
		}
		seen[resource.ID] = true
		if identities != nil {
			if _, ok := r.roster.nodes[resource.Name]; !ok || identities[resource.Name] != "" || resource.Parent != r.roster.kubeID ||
				resource.State != "running" || resource.Runtime != r.roster.version {
				return result, errHybridEvidence
			}
			id, ok := strings.CutPrefix(resource.ID, r.roster.kubeID+":node:")
			if _, err := hex.DecodeString(id); !ok || len(id) != 64 || err != nil {
				return result, errHybridEvidence
			}
			identities[resource.Name] = id
		}
		result.Items++
		if !result.addCapacity(max(resource.CPUMilli, resource.CPU*1000), resource.MemoryBytes, uint64(resource.DiskBytes)) {
			return result, errHybridEvidence
		}
		u := resource.Utilization
		if resource.State == "running" && u != nil && u.ValidFor(resource.Kind) && scenario.fresh(now, u.MeasuredAt) &&
			!u.MeasuredAt.After(snapshot.ObservedAt.Add(30*time.Second)) {
			result.Measured++
			result.OldestMeasurement = oldest(result.OldestMeasurement, u.MeasuredAt)
			updatePeak(&result.MaxSampleCPUMilli, u.CPUMilli)
			updatePeak(&result.MaxSampleMemory, u.MemoryBytes)
		}
	}
	if identities != nil {
		result.RosterSHA256 = r.roster.rosterDigest(identities)
		if !cluster || result.RosterSHA256 == "" {
			return result, errHybridEvidence
		}
	}
	return result, nil
}

func (r hybridReader) publicCloud(ctx context.Context, scenario hybridCase, now time.Time) (hybridReading, error) {
	var result hybridReading
	seen := make(map[string]bool)
	target := r.project.JoinPath("governance", "idle-instances")
	err := r.pages(ctx, target, scenario, "", func(cursor *url.URL) (string, error) {
		var page inventory.IdleInstances
		if err := r.get(ctx, cursor, &page); err != nil {
			return "", err
		}
		if len(page.Items) > hybridPageSize {
			return "", errHybridEvidence
		}
		for _, item := range page.Items {
			if seen[item.ID] || item.Account != scenario.Account || item.Provider != scenario.Provider || item.Region != scenario.Region || item.ID == "" {
				return "", errHybridEvidence
			}
			seen[item.ID] = true
			result.Items++
			proof := item.Evidence
			if proof == nil || (item.State != "active" && item.State != "candidate") || !scenario.fresh(now, proof.Until) ||
				proof.Until.Sub(proof.From) != provider.IdleWindow ||
				(proof.PeriodSeconds != 600 && proof.PeriodSeconds != 3600) ||
				proof.Expected != int(provider.IdleWindow/time.Second)/proof.PeriodSeconds || proof.CPU != proof.Expected ||
				proof.CPUPeak == nil || *proof.CPUPeak < 0 || *proof.CPUPeak > 100 || len(proof.EvidenceSHA256) != 64 {
				continue
			}
			if _, err := hex.DecodeString(proof.EvidenceSHA256); err != nil {
				return "", errHybridEvidence
			}
			result.Measured++
			result.OldestMeasurement = oldest(result.OldestMeasurement, proof.Until)
			updatePeak(&result.MaxCPUPercent, *proof.CPUPeak)
		}
		return page.Next, nil
	})
	return result, err
}

func (r hybridReader) redfish(ctx context.Context, scenario hybridCase, now time.Time) (hybridReading, error) {
	var result hybridReading
	seen := make(map[string]bool)
	target := r.project.JoinPath("assets")
	err := r.pages(ctx, target, scenario, string(provider.BareMetal), func(cursor *url.URL) (string, error) {
		var page inventory.Assets
		if err := r.get(ctx, cursor, &page); err != nil {
			return "", err
		}
		if len(page.Items) > hybridPageSize {
			return "", errHybridEvidence
		}
		for _, item := range page.Items {
			if seen[item.ID] || item.Account != scenario.Account || item.Provider != scenario.Provider || item.Region != scenario.Region ||
				item.Project != r.projectID || item.Kind != provider.BareMetal || item.ID == "" {
				return "", errHybridEvidence
			}
			seen[item.ID] = true
			if scenario.SystemUUID != "" && item.ID != scenario.SystemUUID {
				continue
			}
			if r.roster != nil {
				node, ok := r.roster.bareMetal[item.ID]
				if !ok {
					continue
				}
				if node.Account != scenario.Account || item.OwnershipRevision != node.OwnershipRevision ||
					item.Status != "on" || item.BareMetal == nil || item.BareMetal.Health != "ok" {
					return "", errHybridEvidence
				}
			}
			if item.State != "observed" || item.LastFullSync == nil ||
				!scenario.fresh(now, item.ObservedAt) || !scenario.fresh(now, *item.LastFullSync) {
				continue
			}
			result.Items++
			result.OldestObservation = oldest(result.OldestObservation, item.ObservedAt)
			if item.BareMetal == nil {
				continue
			}
			hardware := item.BareMetal
			if !hardware.Valid() {
				return "", errHybridEvidence
			}
			var cores, bytes int64
			var storage uint64
			if hardware.CoreCount != nil {
				cores = int64(*hardware.CoreCount)
			}
			if hardware.MemoryGiB != nil && *hardware.MemoryGiB < float64(math.MaxInt64)/(1<<30) {
				bytes = int64(*hardware.MemoryGiB * (1 << 30))
			}
			if hardware.Storage != nil && hardware.Storage.RawCapacityBytes != nil {
				storage = *hardware.Storage.RawCapacityBytes
			}
			if !result.addCapacity(cores*1000, bytes, storage) {
				return "", errHybridEvidence
			}
		}
		return page.Next, nil
	})
	return result, err
}

const hybridPageSize = 125

func (r hybridReader) pages(ctx context.Context, target *url.URL, scenario hybridCase, kind string,
	read func(*url.URL) (string, error)) error {
	const maxPages = 8
	params := url.Values{"account": {scenario.Account}, "region": {scenario.Region}, "limit": {strconv.Itoa(hybridPageSize)}}
	if kind != "" {
		params.Set("kind", kind)
	}
	seen := make(map[string]bool, maxPages)
	for range maxPages {
		target.RawQuery = params.Encode()
		next, err := read(target)
		if err != nil || next == "" {
			return err
		}
		if seen[next] || len(next) > 4096 {
			return errHybridEvidence
		}
		seen[next] = true
		params.Set("cursor", next)
	}
	return errHybridEvidence
}

func (r *hybridReading) addCapacity(cpu, mem int64, storage uint64) bool {
	if cpu > math.MaxInt64-r.CPUMilli || mem > math.MaxInt64-r.MemoryBytes || storage > math.MaxUint64-r.StorageBytes {
		return false
	}
	r.CPUMilli += cpu
	r.MemoryBytes += mem
	r.StorageBytes += storage
	return true
}

func oldest(current, value time.Time) time.Time {
	if current.IsZero() || value.Before(current) {
		return value
	}
	return current
}

func updatePeak[T int64 | float64](peak **T, value T) {
	if *peak == nil || value > **peak {
		*peak = &value
	}
}
