package cloudtest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/cmdb"
)

type snapshotPressureRequest struct {
	root, path, token string
	rows              int
	heavy             bool
}

type snapshotPressureResult struct {
	path              string
	rows              int
	started, finished time.Time
	throttled         bool
	err               error
}

func (r snapshotPressureRequest) run(ctx context.Context, server *httptest.Server) (result snapshotPressureResult, retErr error) {
	result.path, result.started = r.path, time.Now()
	defer func() { result.finished = time.Now() }()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+r.root+r.path, nil)
	if err != nil {
		return result, err
	}
	request.Header.Set("Authorization", "Bearer "+r.token)
	request.Header.Set("Accept-Encoding", "identity")
	client := http.Client{Transport: server.Client().Transport}
	response, err := client.Do(request)
	if err != nil {
		return result, err
	}
	defer func() { retErr = errors.Join(retErr, response.Body.Close()) }()
	if response.StatusCode == http.StatusTooManyRequests {
		if response.Header.Get("Retry-After") != "2" || response.Header.Get(models.AssetExportAdmission) != models.AssetExportBusy {
			return result, errors.New("throttled download omitted its retry delay")
		}
		result.throttled = true
		_, err := io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return result, err
	}
	if response.StatusCode != http.StatusOK {
		return result, fmt.Errorf("unexpected export HTTP status %d", response.StatusCode)
	}
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil {
		return result, err
	}
	switch {
	case r.path == largeCSVExport && media == "text/csv":
		result.rows, err = r.verifyCSV(response)
	case r.path == cmdbSnapshotExport && media == cmdb.MediaType:
		result.rows, err = r.verifyCMDB(response.Body)
	default:
		err = fmt.Errorf("unexpected export media type %s", media)
	}
	return result, err
}

func (r snapshotPressureRequest) verifyCSV(response *http.Response) (int, error) {
	if response.ContentLength <= 0 || response.ContentLength > models.AssetExportMaxBytes || response.Header.Get(models.AssetExportRows) != strconv.Itoa(r.rows) {
		return 0, errors.New("CSV has invalid size or row count metadata")
	}
	digest := sha256.New()
	input := csv.NewReader(io.TeeReader(response.Body, digest))
	input.ReuseRecord = true
	header, err := input.Read()
	if err != nil || len(header) != 9 || header[0] != "account" || header[4] != "name" {
		return 0, errors.New("CSV header does not match the asset export")
	}
	prefix := "account-"
	if r.heavy {
		prefix = "export-account-"
	}
	for row := range r.rows {
		fields, err := input.Read()
		if err != nil {
			return row, err
		}
		if fields[2] != "instance" || !strings.HasPrefix(fields[0], prefix) || (!r.heavy && fields[0] == "account-49") ||
			(strings.HasPrefix(fields[4], "export tenant ") != r.heavy) {
			return row, errors.New("CSV returned an asset outside the approved fixture scope")
		}
	}
	if _, err := input.Read(); !errors.Is(err, io.EOF) || hex.EncodeToString(digest.Sum(nil)) != response.Header.Get(models.AssetExportSHA256) {
		return r.rows, errors.New("CSV has trailing data or failed its SHA-256 check")
	}
	return r.rows, nil
}

func (r snapshotPressureRequest) verifyCMDB(body io.Reader) (int, error) {
	input := bufio.NewReaderSize(body, 256<<10)
	digest := sha256.New()
	line, err := input.ReadSlice('\n')
	var first struct {
		Type     string
		Manifest cmdb.Manifest
	}
	project := cmdb.Project{Tenant: "bench", Project: "ops"}
	if r.heavy {
		project = cmdb.Project{Tenant: "exports", Project: "heavy"}
	}
	if err != nil || json.Unmarshal(line, &first) != nil || first.Type != "manifest" || first.Manifest.Project != project ||
		first.Manifest.SchemaVersion != cmdb.SchemaVersion || first.Manifest.CapturedAt.IsZero() {
		return 0, errors.New("CMDB manifest does not match the authorized scope")
	}
	_, _ = digest.Write(line)
	for rows := range r.rows {
		line, err = input.ReadSlice('\n')
		if err != nil {
			return rows, err
		}
		if !bytes.HasPrefix(line, []byte(`{"type":"asset",`)) || !r.verifyCMDBFixtureAsset(line) {
			return rows, errors.New("CMDB returned an asset outside the approved fixture scope")
		}
		_, _ = digest.Write(line)
	}
	line, err = input.ReadSlice('\n')
	var last struct {
		Type    string
		Summary cmdb.Summary
	}
	if err != nil || json.Unmarshal(line, &last) != nil || last.Type != "complete" || last.Summary.Count != r.rows ||
		last.Summary.SHA256 != hex.EncodeToString(digest.Sum(nil)) {
		return r.rows, errors.New("CMDB has no valid completion record")
	}
	if _, err := input.Peek(1); !errors.Is(err, io.EOF) {
		return r.rows, errors.New("CMDB has trailing data")
	}
	return r.rows, nil
}

func (r snapshotPressureRequest) verifyCMDBFixtureAsset(line []byte) bool {
	if r.heavy {
		return bytes.Contains(line, []byte(`"owner_project":"heavy"`)) && bytes.Contains(line, []byte(`"name":"export tenant `))
	}
	return !bytes.Contains(line, []byte(`"account":"account-49"`)) && !bytes.Contains(line, []byte(`"name":"export tenant `)) &&
		(bytes.Contains(line, []byte(`"owner_project":"ops"`)) || bytes.Contains(line, []byte(`"owner_project":"shared"`)))
}
