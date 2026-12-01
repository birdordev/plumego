package models

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	CMDBSnapshotPath     = "cmdb-snapshot"
	AssetExportLargePath = "export-large"
	AssetExportSHA256    = "X-Cloud-Manager-Export-Sha256"
	AssetExportRows      = "X-Cloud-Manager-Export-Rows"
	AssetExportAdmission = "X-Cloud-Manager-Export-Admission"
	AssetExportBusy      = "busy"
	AssetExportMaxBytes  = 128 << 20
)

func AssetCSVColumns() []string {
	return []string{"account", "region", "kind", "id", "name", "status", "inventory_state", "observed_at", "last_full_sync"}
}

func SafeCSVCell(value string) string {
	trimmed := strings.TrimLeftFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	})
	if strings.HasPrefix(value, "\t") || strings.HasPrefix(value, "\r") || strings.HasPrefix(value, "\n") {
		return "'" + value
	}
	first, _ := utf8.DecodeRuneInString(trimmed)
	if strings.ContainsRune("=+-@＝＋－＠", first) {
		return "'" + value
	}
	return value
}
