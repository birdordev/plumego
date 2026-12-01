package commands

import (
	"slices"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/cmdb"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const (
	exportPrimary = "primary"
	exportPeer    = "peer"
	exportCSV     = "csv"
	exportCMDB    = "cmdb"
)

type assetCapacityExportManifest struct {
	PeerTenant  string                    `json:"peer_tenant"`
	PeerProject string                    `json:"peer_project"`
	Primary     assetCapacityExportScope  `json:"primary"`
	Peer        assetCapacityExportScope  `json:"peer"`
	Cases       []assetCapacityExportCase `json:"cases"`
}

type assetCapacityExportScope struct {
	CSVRows         int                     `json:"expected_csv_rows"`
	CMDBRows        int                     `json:"expected_cmdb_rows"`
	AllowedAccounts []string                `json:"allowed_accounts"`
	AllowedProjects []string                `json:"allowed_projects"`
	RequiredAsset   assetCapacityExportMark `json:"required_asset"`
}

type assetCapacityExportMark struct {
	Account string        `json:"account"`
	Region  string        `json:"region"`
	Kind    provider.Kind `json:"kind"`
	ID      string        `json:"id"`
	Name    string        `json:"name"`
}

type assetCapacityExportCase struct {
	Name     string `json:"name"`
	Actor    string `json:"actor"`
	Format   string `json:"format"`
	OffsetMS int    `json:"offset_ms"`
}

func (m assetCapacityExportManifest) valid(tenant string, duration int) bool {
	if m.PeerTenant == tenant || !models.ValidRequestSegment(m.PeerTenant) || !models.ValidRequestSegment(m.PeerProject) ||
		!m.Primary.valid() || !m.Peer.valid() || len(m.Cases) < 5 || len(m.Cases) > 32 ||
		slices.ContainsFunc(m.Primary.AllowedAccounts, func(account string) bool {
			return slices.Contains(m.Peer.AllowedAccounts, account)
		}) {
		return false
	}
	names := make(map[string]bool, len(m.Cases))
	counts := make(map[[2]string]int, 4)
	for _, sample := range m.Cases {
		if !models.ValidRequestSegment(sample.Name) || names[sample.Name] ||
			(sample.Actor != exportPrimary && sample.Actor != exportPeer) ||
			(sample.Format != exportCSV && sample.Format != exportCMDB) ||
			sample.OffsetMS < 0 || sample.OffsetMS >= duration*1000 {
			return false
		}
		names[sample.Name] = true
		counts[[2]string{sample.Actor, sample.Format}]++
	}
	peerCSV, peerCMDB := counts[[2]string{exportPeer, exportCSV}], counts[[2]string{exportPeer, exportCMDB}]
	return counts[[2]string{exportPrimary, exportCSV}] > 0 && counts[[2]string{exportPrimary, exportCMDB}] > 0 &&
		peerCSV > 0 && peerCMDB > 0 && peerCSV+peerCMDB >= 3
}

func (s assetCapacityExportScope) valid() bool {
	if s.CSVRows < 1 || s.CSVRows > inventory.LargeExportMaxRows || s.CMDBRows < 1 || s.CMDBRows > cmdb.MaxAssets ||
		len(s.AllowedAccounts) < 1 || len(s.AllowedAccounts) > 512 || len(s.AllowedProjects) < 1 || len(s.AllowedProjects) > 128 {
		return false
	}
	for i, account := range s.AllowedAccounts {
		if !validExportFixtureCell(account, 256) || slices.Contains(s.AllowedAccounts[:i], account) {
			return false
		}
	}
	for i, project := range s.AllowedProjects {
		if !models.ValidRequestSegment(project) || slices.Contains(s.AllowedProjects[:i], project) {
			return false
		}
	}
	mark := s.RequiredAsset
	return slices.Contains(s.AllowedAccounts, mark.Account) && mark.Kind.Valid() &&
		((mark.Kind == provider.Region && mark.Region == "") || (mark.Kind != provider.Region && validExportFixtureCell(mark.Region, 256))) &&
		validExportFixtureCell(mark.ID, provider.MaxObjectIDSize) && validExportFixtureCell(mark.Name, provider.MaxObjectIDSize)
}

// 验收标记在 CSV 和 NDJSON 中必须保持相同的值。
func validExportFixtureCell(value string, maxBytes int) bool {
	return value != "" && validCapacityText(value, maxBytes) && models.SafeCSVCell(value) == value
}

func (m assetCapacityExportManifest) scope(actor string) assetCapacityExportScope {
	if actor == exportPrimary {
		return m.Primary
	}
	return m.Peer
}

func (s assetCapacityExportScope) expectedRows(format string) int {
	if format == exportCSV {
		return s.CSVRows
	}
	return s.CMDBRows
}
