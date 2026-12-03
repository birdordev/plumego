package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/kvm"
)

type selectedSharedStorageObservation struct {
	At   time.Time `json:"at"`
	Path string    `json:"path"`
}

type selectedSharedStorageHost struct {
	Host        string                           `json:"host"`
	Before      selectedSharedStorageObservation `json:"before"`
	Unavailable selectedSharedStorageObservation `json:"unavailable"`
	Withdrawal  string                           `json:"withdrawal"`
	Rejected    selectedSharedStorageObservation `json:"rejected"`
	Recovered   selectedSharedStorageObservation `json:"recovered"`
	MountInfo   selectedSharedStorageObservation `json:"mountinfo"`
	Readback    selectedSharedStorageObservation `json:"readback"`
	Placement   string                           `json:"placement_id"`
	PlacementAt time.Time                        `json:"placement_at"`
}

type sharedStorageReleaseSelection struct {
	Version       int                         `json:"version"`
	Trial         string                      `json:"trial_id"`
	FailedAt      time.Time                   `json:"fault_at"`
	ReconnectedAt time.Time                   `json:"reconnected_at"`
	FaultLog      string                      `json:"fault_log"`
	DataBefore    string                      `json:"data_before"`
	Rollback      string                      `json:"rollback"`
	Hosts         []selectedSharedStorageHost `json:"hosts"`
	WitnessLogs   []string                    `json:"witness_logs"`
}

func selectSharedStorageSourceFiles(ctx context.Context, archive releaseArchive, p sharedStorageReleasePolicy,
	selection sharedStorageReleaseSelection) (sharedStorageTrialTrace, releaseArtifact, error) {
	seen := make(map[string]bool)
	record := func(path string) (releaseArtifact, error) {
		if err := ctx.Err(); err != nil {
			return releaseArtifact{}, err
		}
		if !validReleaseArtifactPath(path) || seen[path] {
			return releaseArtifact{}, errors.New("invalid or repeated selected shared storage source file")
		}
		seen[path] = true
		ref := releaseArtifact{Path: path, SHA256: archive.digest(path)}
		if ref.SHA256 == "" {
			return releaseArtifact{}, errors.New("cannot hash a selected shared storage source file")
		}
		return ref, nil
	}
	trace := sharedStorageTrialTrace{Version: 1, Trial: p.Trial, WitnessFormat: kvm.StorageWitnessFormat,
		FailedAt: selection.FailedAt, ReconnectedAt: selection.ReconnectedAt, Hosts: make([]sharedStorageHostTrial, len(p.Hosts))}
	var rollback releaseArtifact
	var err error
	trace.FaultLog, err = record(selection.FaultLog)
	if err != nil {
		return trace, rollback, fmt.Errorf("fault_log: %w", err)
	}
	trace.DataBefore.File, err = record(selection.DataBefore)
	if err != nil {
		return trace, rollback, fmt.Errorf("data_before: %w", err)
	}
	rollback, err = record(selection.Rollback)
	if err != nil {
		return trace, rollback, fmt.Errorf("rollback: %w", err)
	}
	hosts := make(map[string]selectedSharedStorageHost, len(selection.Hosts))
	for _, h := range selection.Hosts {
		hosts[h.Host] = h
	}
	for i, expect := range p.Hosts {
		h, ok := hosts[expect.Host]
		if !ok {
			return trace, rollback, errors.New("selected shared storage hosts do not match the approved drill")
		}
		host := sharedStorageHostTrial{Host: h.Host, Withdrawal: h.Withdrawal, Placement: h.Placement, PlacementAt: h.PlacementAt}
		for _, pair := range []struct {
			field  string
			source selectedSharedStorageObservation
			target *sharedStorageObservedFile
		}{
			{"before", h.Before, &host.Before}, {"unavailable", h.Unavailable, &host.Unavailable}, {"rejected", h.Rejected, &host.Rejected},
			{"recovered", h.Recovered, &host.Recovered}, {"mountinfo", h.MountInfo, &host.MountInfo}, {"readback", h.Readback, &host.Readback},
		} {
			ref, err := record(pair.source.Path)
			if err != nil {
				return trace, rollback, fmt.Errorf("shared storage host %q field %s: %w", expect.Host, pair.field, err)
			}
			*pair.target = sharedStorageObservedFile{At: pair.source.At, File: ref}
		}
		trace.Hosts[i] = host
	}
	for _, log := range selection.WitnessLogs {
		if seen[log] {
			return trace, rollback, errors.New("shared storage witness log is also used as a source observation")
		}
	}
	return trace, rollback, nil
}

const sharedStorageWitnessEventCount = 8

type selectedSharedStorageEvent struct {
	event kvm.StorageWitnessObservation
	raw   []byte
}

func readSharedStorageWitnessLogs(ctx context.Context, archive releaseArchive, names []string) ([]selectedSharedStorageEvent, error) {
	invalid := errors.New("invalid or incomplete shared storage witness logs")
	if len(names) == 0 || len(names) > sharedStorageWitnessEventCount {
		return nil, invalid
	}
	seen := make(map[string]bool, len(names))
	events := make([]selectedSharedStorageEvent, 0, sharedStorageWitnessEventCount)
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !validReleaseArtifactPath(name) || seen[name] {
			return nil, invalid
		}
		seen[name] = true
		file, size := archive.openFile(name, maxReleaseEvidence)
		if file == nil {
			return nil, invalid
		}
		raw, readErr := io.ReadAll(io.LimitReader(file, maxReleaseEvidence+1))
		if err := errors.Join(readErr, file.Close()); err != nil || int64(len(raw)) != size {
			return nil, invalid
		}
		for line := range bytes.SplitSeq(bytes.TrimSuffix(raw, []byte{'\n'}), []byte{'\n'}) {
			var event kvm.StorageWitnessObservation
			if len(events) == sharedStorageWitnessEventCount || !models.DecodeUniqueJSONObject(line, &event, true) || event.At.IsZero() {
				return nil, invalid
			}
			events = append(events, selectedSharedStorageEvent{event, line})
		}
	}
	if len(events) != sharedStorageWitnessEventCount {
		return nil, invalid
	}
	slices.SortFunc(events, func(a, b selectedSharedStorageEvent) int { return a.event.At.Compare(b.event.At) })
	for i := 1; i < len(events); i++ {
		if !events[i].event.At.After(events[i-1].event.At) {
			return nil, invalid
		}
	}
	return events, nil
}
