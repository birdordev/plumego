package assets

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
)

const LargeAssetExportRoute = AssetsRoute + "/" + models.AssetExportLargePath

func LargeAssetExportHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	slots := snapshotExportSlots{tenants: make(map[string]struct{})}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store, no-transform")
		token, ok := transport.RequestCredential(r)
		if !ok {
			transport.WriteAccountError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		query, err := assetQuery(r, true)
		if err != nil {
			writeLargeExportError(w, r, err, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		if r.Method == http.MethodHead {
			if _, err := store.BuildAssetExport(ctx, token, query, nil, nil); err != nil {
				writeLargeExportError(w, r, err, logger)
				return
			}
			setCSVDownloadHeaders(w)
			w.WriteHeader(http.StatusOK)
			return
		}
		writeLargeAssetExport(ctx, w, r, store, token, query, &slots, logger)
	})
}

func writeLargeAssetExport(ctx context.Context, w http.ResponseWriter, r *http.Request, store inventory.Store, token string,
	query inventory.Query, slots *snapshotExportSlots, logger plumelog.StructuredLogger,
) {
	includeStorage := r.URL.Query().Get("include_storage") == "true"
	var file *os.File
	var name string
	var writer *csv.Writer
	var admitted bool
	digest := sha256.New()
	sink := boundedAssetExport{remaining: models.AssetExportMaxBytes}
	defer func() {
		if admitted {
			defer slots.release(query.Tenant)
		}
		if file == nil {
			return
		}
		err := file.Close()
		if name != "" {
			err = errors.Join(err, os.Remove(name))
		}
		if err != nil {
			logger.Warn("asset export temporary file cleanup failed", plumelog.Fields{})
		}
	}()
	start := func() error {
		admitted = slots.acquire(query.Tenant)
		if !admitted {
			return inventory.ErrSnapshotExportBusy
		}
		var err error
		file, err = os.CreateTemp("", "cloud-manager-asset-export-*")
		if err != nil {
			return err
		}
		name = file.Name()
		if err := os.Remove(name); err == nil {
			name = ""
		}
		sink.output = io.MultiWriter(file, digest)
		writer = csv.NewWriter(&sink)
		return writeAssetCSVHeader(writer, query.Kind, includeStorage)
	}
	rows, err := store.BuildAssetExport(ctx, token, query, start, func(items []inventory.Asset) error {
		if err := writeAssetCSVRows(writer, query.Kind, includeStorage, items); err != nil {
			return err
		}
		writer.Flush()
		return writer.Error()
	})
	if err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		writeLargeExportError(w, r, err, logger)
		return
	}
	if ctx.Err() != nil {
		writeLargeExportError(w, r, ctx.Err(), logger)
		return
	}
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(45 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		writeLargeExportError(w, r, err, logger)
		return
	}
	length := models.AssetExportMaxBytes - sink.remaining
	setCSVDownloadHeaders(w)
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	w.Header().Set(models.AssetExportSHA256, hex.EncodeToString(digest.Sum(nil)))
	w.Header().Set(models.AssetExportRows, strconv.Itoa(rows))
	w.WriteHeader(http.StatusOK)
	if _, err := io.CopyN(w, file, length); err != nil {
		logger.Warn("asset export download interrupted", plumelog.Fields{})
	}
}

type boundedAssetExport struct {
	output    io.Writer
	remaining int64
}

func (b *boundedAssetExport) Write(p []byte) (int, error) {
	if int64(len(p)) > b.remaining {
		return 0, inventory.ErrExportTooLarge
	}
	n, err := b.output.Write(p)
	b.remaining -= int64(n)
	return n, err
}

func writeLargeExportError(w http.ResponseWriter, r *http.Request, err error, logger plumelog.StructuredLogger) {
	switch {
	case errors.Is(err, inventory.ErrSnapshotExportBusy):
		writeSnapshotExportBusy(w, r, logger)
		return
	case errors.Is(err, inventory.ErrInvalidQuery):
		err = contract.NewErrorBuilder().Type(contract.TypeBadRequest).Message("invalid asset export query").Build()
	case errors.Is(err, inventory.ErrExportTooLarge):
		err = contract.NewErrorBuilder().Type(contract.TypeInvalidRequest).Message("asset export exceeds the row or byte limit").Build()
	case !errors.Is(err, identity.ErrUnauthenticated) && !errors.Is(err, identity.ErrForbidden):
		err = contract.NewErrorBuilder().Type(contract.TypeUnavailable).Message("asset export is unavailable").Build()
	}
	transport.WriteAccountError(w, r, err, logger)
}

func LargeAssetExportOpenAPI(security []openapi.SecurityRequirement, params []openapi.Param) openapi.Op {
	return openapi.Op{OperationID: "exportLargeProjectAssets", Security: security, Params: params,
		Responses: map[string]openapi.Response{
			"200": {Description: "Filtered assets from a single snapshot, up to 200000 rows and 128 MiB. GET includes Content-Length, X-Cloud-Manager-Export-Sha256 and X-Cloud-Manager-Export-Rows.",
				Content: map[string]openapi.MediaType{"text/csv": {Schema: openapi.String}}},
			"400": {Description: "Invalid asset filter"},
			"401": {Description: "Missing or expired credential"},
			"403": {Description: "Project access is unavailable or changed during export"},
			"422": {Description: "The export would exceed the row or byte limit"},
			"429": {Description: "The tenant is exporting a snapshot or this replica has no free CSV download slot. Includes Retry-After and X-Cloud-Manager-Export-Admission: busy."},
			"503": {Description: "The export could not be prepared"},
		}}
}
