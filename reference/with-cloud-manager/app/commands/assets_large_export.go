package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
)

func downloadLargeAssetExport(ctx context.Context, target *url.URL, token, outputPath string, transport http.RoundTripper) (retErr error) {
	if !projecthttp.ValidToken(token) {
		return errors.New("a valid CLOUD_MANAGER_API_TOKEN is required")
	}
	if _, err := os.Lstat(outputPath); !errors.Is(err, os.ErrNotExist) {
		return errors.New("asset export requires a new output file")
	}
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "text/csv")
	request.Header.Set("Accept-Encoding", "identity")
	response, err := projecthttp.NewClient(transport).Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("asset export request failed")
	}
	defer func() { retErr = errors.Join(retErr, response.Body.Close()) }()
	if response.StatusCode != http.StatusOK {
		return &projecthttp.StatusError{Status: response.StatusCode}
	}
	want, err := assetExportResponseDigest(response)
	if err != nil {
		return err
	}
	return saveAssetExport(ctx, outputPath, response.Body, response.ContentLength, want)
}

func assetExportResponseDigest(response *http.Response) (string, error) {
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	digests, counts := response.Header.Values(models.AssetExportSHA256), response.Header.Values(models.AssetExportRows)
	invalid := errors.New("asset export response metadata is invalid")
	if err != nil || media != "text/csv" || response.ContentLength < 1 || response.ContentLength > models.AssetExportMaxBytes ||
		len(digests) != 1 || len(digests[0]) != sha256.Size*2 || len(counts) != 1 || response.Header.Get("Content-Encoding") != "" {
		return "", invalid
	}
	rows, err := strconv.ParseUint(counts[0], 10, 32)
	sum, hexErr := hex.DecodeString(digests[0])
	if err != nil || rows > inventory.LargeExportMaxRows || hexErr != nil || len(sum) != sha256.Size || strings.ToLower(digests[0]) != digests[0] {
		return "", invalid
	}
	return digests[0], nil
}

func saveAssetExport(ctx context.Context, outputPath string, input io.Reader, size int64, want string) (retErr error) {
	file, err := os.CreateTemp(filepath.Dir(outputPath), ".cloud-manager-asset-export-*")
	if err != nil {
		return err
	}
	name := file.Name()
	defer func() { retErr = errors.Join(retErr, os.Remove(name)) }()
	digest := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, digest), io.LimitReader(input, size+1))
	if err == nil && (n != size || hex.EncodeToString(digest.Sum(nil)) != want) {
		err = errors.New("asset export size or SHA-256 does not match")
	}
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close(), ctx.Err()); err != nil {
		return err
	}
	return os.Link(name, outputPath)
}
