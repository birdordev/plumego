package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/provider"
)

type AssetCapacityManifest struct {
	Tenant          string                           `json:"tenant"`
	Project         string                           `json:"project"`
	APIRevision     string                           `json:"api_revision,omitempty"`
	Rate            int                              `json:"requests_per_second"`
	DurationSeconds int                              `json:"duration_seconds"`
	Workers         int                              `json:"workers"`
	MaxP95MS        int                              `json:"maximum_p95_ms"`
	Cases           []AssetCapacityQueryCase         `json:"cases"`
	Inventory       *AssetCapacityInventoryManifest  `json:"inventory,omitempty"`
	Operations      *AssetCapacityOperationsManifest `json:"operations,omitempty"`
	ExportPressure  *assetCapacityExportManifest     `json:"export_pressure,omitempty"`
}

type AssetCapacityQueryCase struct {
	Name            string                 `json:"name"`
	Kind            provider.Kind          `json:"kind,omitempty"`
	Limit           int                    `json:"limit"`
	Account         string                 `json:"account,omitempty"`
	Region          string                 `json:"region,omitempty"`
	Search          string                 `json:"q,omitempty"`
	ExpectedItems   *int                   `json:"expected_items"`
	AllowedProjects []string               `json:"allowed_projects,omitempty"`
	RequiredAsset   *AssetCapacityIdentity `json:"required_asset,omitempty"`
}

type AssetCapacityIdentity struct {
	Project string `json:"project"`
	Account string `json:"account"`
	Region  string `json:"region"`
	ID      string `json:"id"`
}

type assetCapacityPage struct {
	Items []struct {
		AssetCapacityIdentity
		Kind provider.Kind `json:"kind"`
	} `json:"items"`
}

func ReadAssetCapacityManifest(input io.Reader, tenant, project string) (AssetCapacityManifest, string, error) {
	var m AssetCapacityManifest
	data, err := projecthttp.ReadInput(input, inventoryScopeManifestLimit+(128<<10))
	if err != nil {
		return m, "", err
	}
	if !models.DecodeUniqueJSONObject(data, &m, false) || m.Tenant != tenant || m.Project != project ||
		(m.APIRevision != "" && !models.ValidBuildRevision(m.APIRevision)) ||
		m.Rate < 1 || m.Rate > 1000 || m.DurationSeconds < 1 || m.DurationSeconds > 600 ||
		m.Rate*m.DurationSeconds > 120000 || m.Workers < 1 || m.Workers > 128 || m.MaxP95MS < 1 || m.MaxP95MS > 5000 ||
		len(m.Cases) < 1 || len(m.Cases) > min(32, m.Rate*m.DurationSeconds) {
		return AssetCapacityManifest{}, "", errors.New("invalid asset capacity workload or project")
	}
	if m.Operations != nil && !m.Operations.valid(m.DurationSeconds) {
		return AssetCapacityManifest{}, "", errors.New("invalid asset capacity operation workload")
	}
	if m.ExportPressure != nil && (m.APIRevision == "" || !m.ExportPressure.valid(m.Tenant, m.DurationSeconds)) {
		return AssetCapacityManifest{}, "", errors.New("invalid asset capacity export workload")
	}
	if m.Inventory != nil && m.Inventory.RepeatSince != nil {
		since := *m.Inventory.RepeatSince
		if since.IsZero() || since.Nanosecond()%1000 != 0 || (m.Operations != nil && !since.Before(m.Operations.StartAt)) {
			return AssetCapacityManifest{}, "", errors.New("invalid asset capacity inventory repeat start")
		}
	}
	names := make(map[string]bool, len(m.Cases))
	for i := range m.Cases {
		c := &m.Cases[i]
		if len(c.AllowedProjects) == 0 {
			c.AllowedProjects = []string{project}
		}
		if names[c.Name] || !c.valid() {
			return AssetCapacityManifest{}, "", errors.New("invalid or duplicate asset capacity query case")
		}
		names[c.Name] = true
	}
	digest := sha256.Sum256(data)
	return m, hex.EncodeToString(digest[:]), nil
}

func (c AssetCapacityQueryCase) valid() bool {
	if !models.ValidRequestSegment(c.Name) || (c.Kind != "" && !c.Kind.Valid()) || c.Limit < 1 || c.Limit > 200 ||
		c.ExpectedItems == nil || *c.ExpectedItems < 0 || *c.ExpectedItems > c.Limit ||
		!validCapacityText(c.Account, 256) || !validCapacityText(c.Region, 256) || !validCapacityText(c.Search, 256) ||
		len(c.AllowedProjects) > 32 {
		return false
	}
	for i, project := range c.AllowedProjects {
		if !models.ValidRequestSegment(project) || slices.Contains(c.AllowedProjects[:i], project) {
			return false
		}
	}
	id := c.RequiredAsset
	return id == nil || *c.ExpectedItems > 0 && slices.Contains(c.AllowedProjects, id.Project) &&
		id.Account != "" && validCapacityText(id.Account, 256) && (c.Account == "" || c.Account == id.Account) &&
		id.Region != "" && validCapacityText(id.Region, 256) && (c.Region == "" || c.Region == id.Region) &&
		id.ID != "" && validCapacityText(id.ID, provider.MaxObjectIDSize)
}

func validCapacityText(value string, limit int) bool {
	return len(value) <= limit && !strings.ContainsFunc(value, unicode.IsControl)
}

func (c AssetCapacityQueryCase) target(base *url.URL) *url.URL {
	target := *base
	values := url.Values{"limit": {strconv.Itoa(c.Limit)}}
	for name, value := range map[string]string{"kind": string(c.Kind), "account": c.Account, "region": c.Region, "q": c.Search} {
		if value != "" {
			values.Set(name, value)
		}
	}
	target.RawQuery = values.Encode()
	return &target
}

func (c AssetCapacityQueryCase) check(page assetCapacityPage) error {
	if page.Items == nil || len(page.Items) != *c.ExpectedItems {
		return errors.New("asset API returned an unexpected page size")
	}
	found := c.RequiredAsset == nil
	for _, item := range page.Items {
		if item.ID == "" || item.Account == "" || item.Region == "" || !item.Kind.Valid() || (c.Kind != "" && item.Kind != c.Kind) ||
			!slices.Contains(c.AllowedProjects, item.Project) ||
			(c.Account != "" && item.Account != c.Account) || (c.Region != "" && item.Region != c.Region) {
			return errors.New("asset API returned an item outside the expected scope")
		}
		if required := c.RequiredAsset; required != nil && item.AssetCapacityIdentity == *required {
			found = true
		}
	}
	if !found {
		return errors.New("asset API did not return the required item")
	}
	return nil
}
