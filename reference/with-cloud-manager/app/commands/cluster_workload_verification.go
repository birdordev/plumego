package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const workloadVerificationPageSize = 100

type workloadVerificationScope struct {
	Tenant  string `json:"tenant"`
	Project string `json:"project"`
	Account string `json:"account"`
	Region  string `json:"region"`
	Cluster string `json:"cluster"`
}

type workloadIdentity struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	UID       string `json:"uid"`
}

type workloadVerificationManifest struct {
	workloadVerificationScope
	Version       int                `json:"version"`
	ObservedSince time.Time          `json:"observed_since"`
	Expected      []workloadIdentity `json:"expected_workloads"`
}

type workloadVerificationReport struct {
	workloadVerificationScope
	Version           int       `json:"version"`
	APIBase           string    `json:"api_base"`
	ManifestSHA256    string    `json:"manifest_sha256"`
	Snapshot          string    `json:"snapshot"`
	ObservedSince     time.Time `json:"observed_since"`
	ObservedAt        time.Time `json:"observed_at"`
	ExpectedWorkloads int       `json:"expected_workloads"`
	ObservedWorkloads int       `json:"observed_workloads"`
	Issues            []string  `json:"issues"`
	ThresholdMet      bool      `json:"threshold_met"`
}

func runClusterWorkloadVerification(ctx context.Context, base, projectURL *url.URL, tenant, project, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper,
) error {
	raw, err := projecthttp.ReadInput(input, 2<<20)
	if err != nil {
		return err
	}
	var manifest workloadVerificationManifest
	if !decodeUniqueObject(raw, &manifest, true) || manifest.Version != 1 || manifest.Tenant != tenant || manifest.Project != project ||
		!models.ValidRequestSegment(manifest.Account) || !models.ValidRequestSegment(manifest.Region) || len(manifest.Region) > 128 ||
		!models.ValidRequestSegment(manifest.Cluster) || len(manifest.Cluster) > 128 || manifest.ObservedSince.IsZero() ||
		manifest.Expected == nil || len(manifest.Expected) > provider.MaxClusterWorkloads {
		return errors.New("invalid cluster workload verification manifest or scope")
	}
	expected := make([]provider.ClusterWorkload, len(manifest.Expected))
	for i, item := range manifest.Expected {
		expected[i] = provider.ClusterWorkload{Namespace: item.Namespace, Kind: item.Kind, Name: item.Name, UID: item.UID}
	}
	if err := provider.NormalizeClusterWorkloads(expected); err != nil {
		return errors.New("invalid or duplicate workload identities in verification manifest")
	}

	target := projectURL.JoinPath("assets", "kubernetes-clusters", url.PathEscape(manifest.Cluster), "workloads")
	query := url.Values{"account": {manifest.Account}, "region": {manifest.Region}, "limit": {strconv.Itoa(workloadVerificationPageSize)}}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	snapshot, observed, err := readVerifiedWorkloadPages(ctx, target, query, token, transport)
	if err != nil {
		return err
	}
	report := workloadVerificationReport{
		workloadVerificationScope: manifest.workloadVerificationScope, Version: 1, APIBase: base.String(),
		ManifestSHA256: releaseSHA256(raw), Snapshot: snapshot.Snapshot, ObservedSince: manifest.ObservedSince.UTC(),
		ObservedAt: snapshot.ObservedAt.UTC(), ExpectedWorkloads: len(expected), ObservedWorkloads: len(observed), Issues: []string{},
	}
	if snapshot.ObservedAt.Before(manifest.ObservedSince) {
		report.Issues = append(report.Issues, "snapshot_before_minimum")
	}
	if !sameWorkloadIdentities(expected, observed) {
		report.Issues = append(report.Issues, "workload_set_mismatch")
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

func readVerifiedWorkloadPages(ctx context.Context, target *url.URL, query url.Values, token string,
	transport http.RoundTripper,
) (inventory.ClusterSnapshotInfo, []provider.ClusterWorkload, error) {
	var snapshot inventory.ClusterSnapshotInfo
	items := make([]provider.ClusterWorkload, 0)
	plan := projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK}
	invalid := errors.New("invalid or inconsistent cluster workload page")
	var payload bytes.Buffer
	for offset := 0; ; {
		target.RawQuery = query.Encode()
		payload.Reset()
		if err := projecthttp.Run(ctx, plan, token, nil, &payload, transport); err != nil {
			return inventory.ClusterSnapshotInfo{}, nil, err
		}
		var page inventory.ClusterWorkloadsPage
		if !decodeUniqueObject(payload.Bytes(), &page, true) || !models.ValidRequestSegment(page.Snapshot) ||
			page.ObservedAt.IsZero() || page.Total < offset || page.Total > provider.MaxClusterWorkloads ||
			page.Workloads == nil || len(page.Workloads) != min(workloadVerificationPageSize, page.Total-offset) {
			return inventory.ClusterSnapshotInfo{}, nil, invalid
		}
		if offset == 0 {
			snapshot = page.ClusterSnapshotInfo
			query.Set("snapshot", snapshot.Snapshot)
		} else if page.Snapshot != snapshot.Snapshot || !page.ObservedAt.Equal(snapshot.ObservedAt) || page.Total != snapshot.Total {
			return inventory.ClusterSnapshotInfo{}, nil, invalid
		}
		items = append(items, page.Workloads...)
		end := offset + len(page.Workloads)
		if end == page.Total {
			if page.NextOffset != 0 || provider.NormalizeClusterWorkloads(items) != nil {
				return inventory.ClusterSnapshotInfo{}, nil, invalid
			}
			return snapshot, items, nil
		}
		if page.NextOffset != end {
			return inventory.ClusterSnapshotInfo{}, nil, invalid
		}
		offset = end
		query.Set("offset", strconv.Itoa(offset))
	}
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
