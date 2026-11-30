package commands

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type nodePoolVerificationManifest struct {
	clusterVerificationScope
	Version       int                        `json:"version"`
	APIRevision   string                     `json:"api_revision"`
	ObservedSince time.Time                  `json:"observed_since"`
	Expected      []provider.ClusterNodePool `json:"expected_node_pools"`
}

type nodePoolVerificationReport struct {
	clusterVerificationScope
	Version        int       `json:"version"`
	APIBase        string    `json:"api_base"`
	APIRevision    string    `json:"api_revision"`
	ManifestSHA256 string    `json:"manifest_sha256"`
	Snapshot       string    `json:"snapshot"`
	ObservedSince  time.Time `json:"observed_since"`
	ObservedAt     time.Time `json:"observed_at"`
	ExpectedPools  int       `json:"expected_node_pools"`
	ObservedPools  int       `json:"observed_node_pools"`
	Issues         []string  `json:"issues"`
	ThresholdMet   bool      `json:"threshold_met"`
}

func runClusterNodePoolVerification(ctx context.Context, base, projectURL *url.URL, tenant, project, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper,
) error {
	raw, err := projecthttp.ReadInput(input, 2<<20)
	if err != nil {
		return err
	}
	var manifest nodePoolVerificationManifest
	if !models.DecodeUniqueJSONObject(raw, &manifest, true) || manifest.Version != 1 ||
		!manifest.valid(tenant, project) || !models.ValidBuildRevision(manifest.APIRevision) ||
		manifest.ObservedSince.IsZero() || provider.NormalizeClusterNodePools(manifest.Expected) != nil {
		return errors.New("invalid cluster node pool verification manifest or scope")
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if transport == nil {
		transport = http.DefaultTransport
	}
	checked := &releaseRevisionTransport{next: transport, expected: manifest.APIRevision}
	snapshot, observed, err := readVerifiedClusterPages(ctx, manifest.target(projectURL, "node-pools"), token, checked,
		provider.MaxClusterNodePools, func(page inventory.ClusterNodePoolsPage) (inventory.ClusterSnapshotInfo, []provider.ClusterNodePool) {
			return page.ClusterSnapshotInfo, page.Pools
		})
	if err != nil {
		if checked.hasRejected() {
			return errors.New("cluster node pool API build revision was not verified")
		}
		return err
	}
	if provider.NormalizeClusterNodePools(observed) != nil {
		return errors.New("invalid or duplicate node pools in observed snapshot")
	}

	report := nodePoolVerificationReport{
		clusterVerificationScope: manifest.clusterVerificationScope, Version: 1, APIBase: base.String(),
		APIRevision: manifest.APIRevision, ManifestSHA256: releaseSHA256(raw), Snapshot: snapshot.Snapshot,
		ObservedSince: manifest.ObservedSince.UTC(), ObservedAt: snapshot.ObservedAt.UTC(),
		ExpectedPools: len(manifest.Expected), ObservedPools: len(observed), Issues: []string{},
	}
	if snapshot.ObservedAt.Before(manifest.ObservedSince) {
		report.Issues = append(report.Issues, "snapshot_before_minimum")
	}
	if !reflect.DeepEqual(manifest.Expected, observed) {
		report.Issues = append(report.Issues, "node_pool_projection_mismatch")
	}
	report.ThresholdMet = len(report.Issues) == 0
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if !report.ThresholdMet {
		return errors.New("cluster node pool snapshot did not match the verification manifest")
	}
	return nil
}
