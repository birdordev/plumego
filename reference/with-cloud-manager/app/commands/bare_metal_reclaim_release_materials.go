package commands

import (
	"errors"
	"time"

	"with-cloud-manager/app/models"
)

type signedReclaimFiles struct {
	Version      int             `json:"version"`
	PolicySHA256 string          `json:"policy_sha256"`
	Sanitization releaseArtifact `json:"sanitization"`
	Isolation    releaseArtifact `json:"isolation"`
	Rollback     releaseArtifact `json:"rollback"`
}

type reclaimSanitizationRecord struct {
	reclaimReleaseTarget
	Version int                  `json:"version"`
	Disks   []reclaimDiskOutcome `json:"disks"`
}

type reclaimDiskOutcome struct {
	reclaimReleaseDisk
	StartedAt   time.Time       `json:"started_at"`
	CompletedAt time.Time       `json:"completed_at"`
	Verified    *bool           `json:"verified"`
	Raw         releaseArtifact `json:"raw"`
}

type reclaimIsolationRecord struct {
	reclaimReleaseTarget
	Version  int                   `json:"version"`
	Networks []reclaimNetworkProbe `json:"networks"`
}

type reclaimNetworkProbe struct {
	Network string `json:"network"`
	reclaimIsolationWindow
	Blocked *bool           `json:"blocked"`
	Raw     releaseArtifact `json:"raw"`
}

type reclaimIsolationWindow struct {
	From    time.Time `json:"from"`
	Through time.Time `json:"through"`
}

type reclaimReleaseMeasurements struct {
	VerifiedDisks       int                    `json:"verified_disks"`
	IsolatedNetworks    int                    `json:"isolated_networks"`
	Isolation           reclaimIsolationWindow `json:"isolation_window"`
	FirstDiskStartedAt  time.Time              `json:"first_disk_started_at"`
	LastDiskCompletedAt time.Time              `json:"last_disk_completed_at"`
}

func verifyReclaimReleaseMaterials(archive releaseArchive, policy reclaimReleasePolicy, files signedReclaimFiles,
	claimed, deadline time.Time) (reclaimReleaseMeasurements, error) {
	var summary reclaimReleaseMeasurements
	paths, digests := make(map[string]bool), make(map[string]bool)
	reserve := func(ref releaseArtifact) bool {
		if !ref.valid() || paths[ref.Path] || digests[ref.SHA256] {
			return false
		}
		paths[ref.Path], digests[ref.SHA256] = true, true
		return true
	}
	if !reserve(files.Sanitization) || !reserve(files.Isolation) || !reserve(files.Rollback) {
		return summary, errors.New("bare-metal release evidence has invalid or repeated artifacts")
	}
	sanitization, sanitized := archive.readVerifiedWithin(files.Sanitization, maxReleaseEvidence)
	isolation, isolated := archive.readVerifiedWithin(files.Isolation, maxReleaseEvidence)
	if !sanitized || !isolated || !archive.verify(files.Rollback) {
		return summary, errors.New("bare-metal release artifacts do not match the signed references")
	}
	verifyRaw := func(ref releaseArtifact) bool { return reserve(ref) && archive.verify(ref) }
	window, err := verifyReclaimIsolation(policy, isolation, claimed, deadline, verifyRaw)
	if err != nil {
		return summary, err
	}
	verifiedDisks, firstDisk, lastDisk, err := verifyReclaimDisks(policy, sanitization, window, verifyRaw)
	if err != nil {
		return summary, err
	}
	return reclaimReleaseMeasurements{VerifiedDisks: verifiedDisks, IsolatedNetworks: len(policy.Networks),
		Isolation: window, FirstDiskStartedAt: firstDisk, LastDiskCompletedAt: lastDisk}, nil
}

func verifyReclaimIsolation(policy reclaimReleasePolicy, raw []byte, claimed, deadline time.Time, verify func(releaseArtifact) bool) (reclaimIsolationWindow, error) {
	var record reclaimIsolationRecord
	if !models.DecodeUniqueJSONObject(raw, &record, true) || record.Version != 1 ||
		record.reclaimReleaseTarget != policy.reclaimReleaseTarget || len(record.Networks) != len(policy.Networks) {
		return reclaimIsolationWindow{}, errors.New("isolation record does not match the approved device and networks")
	}
	networks := make(map[string]bool, len(policy.Networks))
	for _, network := range policy.Networks {
		networks[network] = true
	}
	window := reclaimIsolationWindow{From: claimed, Through: deadline}
	for _, probe := range record.Networks {
		if !networks[probe.Network] || probe.Blocked == nil || !*probe.Blocked ||
			probe.From.Before(claimed) || !probe.From.Before(probe.Through) || probe.Through.After(deadline) || !verify(probe.Raw) {
			return reclaimIsolationWindow{}, errors.New("an approved network lacks a valid isolation observation")
		}
		delete(networks, probe.Network)
		if probe.From.After(window.From) {
			window.From = probe.From
		}
		if probe.Through.Before(window.Through) {
			window.Through = probe.Through
		}
	}
	if !window.From.Before(window.Through) {
		return reclaimIsolationWindow{}, errors.New("approved network observations have no common isolation window")
	}
	return window, nil
}

func verifyReclaimDisks(policy reclaimReleasePolicy, raw []byte, isolated reclaimIsolationWindow,
	verify func(releaseArtifact) bool) (int, time.Time, time.Time, error) {
	var record reclaimSanitizationRecord
	var first, last time.Time
	if !models.DecodeUniqueJSONObject(raw, &record, true) || record.Version != 1 ||
		record.reclaimReleaseTarget != policy.reclaimReleaseTarget || len(record.Disks) != len(policy.Disks) {
		return 0, first, last, errors.New("sanitization record does not match the approved device and disk inventory")
	}
	methods := make(map[string]string, len(policy.Disks))
	for _, disk := range policy.Disks {
		methods[disk.ID] = disk.Method
	}
	for _, disk := range record.Disks {
		method, exists := methods[disk.ID]
		if !exists || disk.Method != method || disk.Verified == nil || !*disk.Verified ||
			disk.StartedAt.Before(isolated.From) || !disk.StartedAt.Before(disk.CompletedAt) ||
			disk.CompletedAt.After(isolated.Through) || !verify(disk.Raw) {
			return 0, time.Time{}, time.Time{}, errors.New("an approved disk lacks a valid and independently archived sanitization result")
		}
		delete(methods, disk.ID)
		if first.IsZero() || disk.StartedAt.Before(first) {
			first = disk.StartedAt
		}
		if disk.CompletedAt.After(last) {
			last = disk.CompletedAt
		}
	}
	return len(record.Disks), first, last, nil
}
