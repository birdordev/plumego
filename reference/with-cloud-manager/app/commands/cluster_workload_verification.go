package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type workloadIdentity struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	UID       string `json:"uid"`
}

type workloadVerificationManifest struct {
	clusterVerificationScope
	Version         int                `json:"version"`
	APIRevision     string             `json:"api_revision,omitempty"`
	ObservedSince   time.Time          `json:"observed_since"`
	WatchRoundSince *time.Time         `json:"watch_round_since,omitempty"`
	Expected        []workloadIdentity `json:"expected_workloads"`
}

type workloadVerificationReport struct {
	clusterVerificationScope
	Version             int        `json:"version"`
	APIBase             string     `json:"api_base"`
	APIRevision         string     `json:"api_revision,omitempty"`
	ManifestSHA256      string     `json:"manifest_sha256"`
	Snapshot            string     `json:"snapshot"`
	ObservedSince       time.Time  `json:"observed_since"`
	ObservedAt          time.Time  `json:"observed_at"`
	WatchRoundSince     *time.Time `json:"watch_round_since,omitempty"`
	WatchRoundStartedAt *time.Time `json:"watch_round_started_at,omitempty"`
	ExpectedWorkloads   int        `json:"expected_workloads"`
	ObservedWorkloads   int        `json:"observed_workloads"`
	Issues              []string   `json:"issues"`
	ThresholdMet        bool       `json:"threshold_met"`
}

func runClusterWorkloadVerification(ctx context.Context, base, projectURL *url.URL, tenant, project, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper,
) error {
	raw, err := projecthttp.ReadInput(input, 2<<20)
	if err != nil {
		return err
	}
	var manifest workloadVerificationManifest
	if !models.DecodeUniqueJSONObject(raw, &manifest, true) || manifest.Version != 1 ||
		!manifest.valid(tenant, project) || manifest.ObservedSince.IsZero() ||
		(manifest.APIRevision != "" && !models.ValidBuildRevision(manifest.APIRevision)) ||
		(manifest.WatchRoundSince != nil && (manifest.WatchRoundSince.IsZero() || manifest.APIRevision == "")) ||
		manifest.Expected == nil || len(manifest.Expected) > provider.MaxClusterWorkloads {
		return errors.New("invalid cluster workload verification manifest or scope")
	}
	expected, err := normalizeExpectedWorkloadIdentities(manifest.Expected)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var revisionCheck *releaseRevisionTransport
	if manifest.APIRevision != "" {
		if transport == nil {
			transport = http.DefaultTransport
		}
		revisionCheck = &releaseRevisionTransport{next: transport, expected: manifest.APIRevision}
		transport = revisionCheck
	}
	snapshot, observed, err := readWorkloadVerificationSnapshot(ctx, manifest.target(projectURL, "workloads"), token, transport)
	if err != nil {
		return workloadVerificationReadError(err, revisionCheck)
	}
	report := workloadVerificationReport{
		clusterVerificationScope: manifest.clusterVerificationScope, Version: 1, APIBase: base.String(), APIRevision: manifest.APIRevision,
		ManifestSHA256: releaseSHA256(raw), Snapshot: snapshot.Snapshot, ObservedSince: manifest.ObservedSince.UTC(),
		ObservedAt: snapshot.ObservedAt.UTC(), ExpectedWorkloads: len(expected), ObservedWorkloads: len(observed), Issues: []string{},
	}
	if snapshot.ObservedAt.Before(manifest.ObservedSince) {
		report.Issues = append(report.Issues, "snapshot_before_minimum")
	}
	if !sameWorkloadIdentities(expected, observed) {
		report.Issues = append(report.Issues, "workload_set_mismatch")
	}
	if manifest.WatchRoundSince != nil {
		since := manifest.WatchRoundSince.UTC()
		report.WatchRoundSince = &since
		status, err := readVerificationWatchStatus(ctx, manifest.target(projectURL, "workloads/status"), token, transport)
		if err != nil {
			return workloadVerificationReadError(err, revisionCheck)
		}
		at, issue, err := verifyClusterWorkloadWatch(status, snapshot, since)
		if err != nil {
			return err
		}
		report.WatchRoundStartedAt = at
		if issue != "" {
			report.Issues = append(report.Issues, issue)
		}
	}
	report.ThresholdMet = len(report.Issues) == 0
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if !report.ThresholdMet {
		return errors.New("cluster workload snapshot did not match the verification manifest")
	}
	return nil
}

func workloadVerificationReadError(err error, revision *releaseRevisionTransport) error {
	if revision != nil && revision.hasRejected() {
		return errors.New("cluster workload API build revision was not verified")
	}
	return err
}

func readVerificationWatchStatus(ctx context.Context, target *url.URL, token string, transport http.RoundTripper) (inventory.ClusterWorkloadStatus, error) {
	var payload bytes.Buffer
	plan := projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK}
	if err := projecthttp.Run(ctx, plan, token, nil, &payload, transport); err != nil {
		return inventory.ClusterWorkloadStatus{}, err
	}
	var status inventory.ClusterWorkloadStatus
	if !models.DecodeUniqueJSONObject(payload.Bytes(), &status, true) || status.AsOf.IsZero() {
		return inventory.ClusterWorkloadStatus{}, errors.New("invalid cluster workload status")
	}
	return status, nil
}

func verifyClusterWorkloadWatch(status inventory.ClusterWorkloadStatus, snapshot inventory.ClusterSnapshotInfo, since time.Time) (*time.Time, string, error) {
	current := status.Snapshot
	if current == nil || current.ID != snapshot.Snapshot || current.Total != snapshot.Total ||
		!current.ObservedAt.Equal(snapshot.ObservedAt) {
		return nil, "", errors.New("cluster workload snapshot changed during watch verification")
	}
	started := current.WatchRoundStartedAt
	if status.State != "observing" || status.Watch == nil || !status.Watch.Enabled ||
		started == nil || started.IsZero() || started.After(status.AsOf) {
		return nil, "watch_round_unverified", nil
	}
	at := started.UTC()
	if at.Before(since) {
		return &at, "watch_round_before_minimum", nil
	}
	return &at, "", nil
}

func normalizeExpectedWorkloadIdentities(expected []workloadIdentity) ([]provider.ClusterWorkload, error) {
	if expected == nil || len(expected) > provider.MaxClusterWorkloads {
		return nil, errors.New("invalid expected workload count in verification manifest")
	}
	items := make([]provider.ClusterWorkload, len(expected))
	for i, item := range expected {
		items[i] = provider.ClusterWorkload{Namespace: item.Namespace, Kind: item.Kind, Name: item.Name, UID: item.UID}
	}
	if err := provider.NormalizeClusterWorkloads(items); err != nil {
		return nil, errors.New("invalid or duplicate workload identities in verification manifest")
	}
	return items, nil
}

func readWorkloadVerificationSnapshot(ctx context.Context, target *url.URL, token string,
	transport http.RoundTripper,
) (inventory.ClusterSnapshotInfo, []provider.ClusterWorkload, error) {
	snapshot, items, err := readVerifiedClusterPages(ctx, target, token, transport, provider.MaxClusterWorkloads,
		func(page inventory.ClusterWorkloadsPage) (inventory.ClusterSnapshotInfo, []provider.ClusterWorkload) {
			return page.ClusterSnapshotInfo, page.Workloads
		})
	if err == nil && provider.NormalizeClusterWorkloads(items) != nil {
		err = errors.New("invalid or inconsistent cluster workload page")
	}
	return snapshot, items, err
}

func sameWorkloadIdentities(expected, observed []provider.ClusterWorkload) bool {
	if len(expected) != len(observed) {
		return false
	}
	for i, want := range expected {
		got := observed[i]
		if want.UID != got.UID || want.Namespace != got.Namespace || want.Kind != got.Kind || want.Name != got.Name {
			return false
		}
	}
	return true
}
