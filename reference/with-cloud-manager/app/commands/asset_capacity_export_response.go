package commands

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/cmdb"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func verifyCapacityCSV(response *http.Response, scope assetCapacityExportScope) (cmdb.Summary, error) {
	invalid := errors.New("invalid asset CSV export")
	want, err := assetExportResponseDigest(response)
	if err != nil || response.Header.Get(models.AssetExportRows) != strconv.Itoa(scope.CSVRows) {
		return cmdb.Summary{}, invalid
	}
	body := &io.LimitedReader{R: response.Body, N: response.ContentLength + 1}
	hash := sha256.New()
	const recordBytes = 64 << 10
	record := &io.LimitedReader{R: io.TeeReader(body, hash), N: recordBytes}
	reader := csv.NewReader(record)
	reader.ReuseRecord = true
	header, err := reader.Read()
	if err != nil || record.N == 0 || !slices.Equal(header, models.AssetCSVColumns()) {
		return cmdb.Summary{}, invalid
	}
	accounts := exportScopeSet(scope.AllowedAccounts)
	count, marks := 0, 0
	for {
		// 已预读的字节仍计入下一条 CSV 记录的读入预算。
		buffered := response.ContentLength + 1 - body.N - reader.InputOffset()
		record.N = recordBytes - buffered
		fields, err := reader.Read()
		if record.N == 0 {
			return cmdb.Summary{}, invalid
		}
		if err == io.EOF {
			break
		}
		if err != nil || count == scope.CSVRows || !accounts[fields[0]] || !provider.Kind(fields[2]).Valid() || fields[3] == "" {
			return cmdb.Summary{}, invalid
		}
		if scope.RequiredAsset == (assetCapacityExportMark{fields[0], fields[1], provider.Kind(fields[2]), fields[3], fields[4]}) {
			marks++
		}
		count++
	}
	if count != scope.CSVRows || marks != 1 || body.N != 1 || hex.EncodeToString(hash.Sum(nil)) != want {
		return cmdb.Summary{}, invalid
	}
	return cmdb.Summary{Count: count, SHA256: want}, nil
}

func verifyCapacityCMDB(response *http.Response, project cmdb.Project, scope assetCapacityExportScope) (cmdb.Summary, error) {
	invalid := errors.New("invalid project CMDB export")
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || media != cmdb.MediaType || response.Header.Get("Content-Encoding") != "" {
		return cmdb.Summary{}, invalid
	}
	accounts, projects := exportScopeSet(scope.AllowedAccounts), exportScopeSet(scope.AllowedProjects)
	marks, rows := 0, 0
	summary, err := cmdb.VerifySourceSnapshot(response.Body, project, func(asset inventory.CMDBAsset) error {
		rows++
		if rows > scope.CMDBRows || !accounts[asset.Account] || !projects[asset.OwnerProject] {
			return invalid
		}
		if scope.RequiredAsset == (assetCapacityExportMark{asset.Account, asset.Region, asset.Kind, asset.ID, asset.Name}) {
			marks++
		}
		return nil
	})
	if err != nil || summary.Count != scope.CMDBRows || marks != 1 {
		return cmdb.Summary{}, invalid
	}
	return summary, nil
}

func exportScopeSet(values []string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		set[value] = true
	}
	return set
}
