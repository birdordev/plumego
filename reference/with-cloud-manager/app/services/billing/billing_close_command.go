package billingservice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"

	"with-cloud-manager/internal/billing"
)

func runBillingClose(ctx context.Context, store billing.Store, args []string, output io.Writer) error {
	if len(args) != 2 {
		return errors.New(billingStorageUsage)
	}
	if args[0] == "billing-verify-project-close" {
		return runBillingProjectClose(ctx, store, args[1], output)
	}
	var manifest billing.CloseManifest
	digest, err := readCloseManifest(args[1], 32<<10, &manifest)
	if err != nil {
		return err
	}
	report, err := store.VerifyClose(ctx, manifest)
	if err != nil {
		return billingStorageError(err)
	}
	result := struct {
		billing.CloseReport
		ManifestSHA256 string `json:"manifest_sha256"`
	}{CloseReport: report, ManifestSHA256: digest}
	return writeCloseResult(output, result, report.Passed)
}

func runBillingProjectClose(ctx context.Context, store billing.Store, path string, output io.Writer) error {
	var manifest billing.ProjectCloseManifest
	digest, err := readCloseManifest(path, ProjectCloseManifestLimit, &manifest)
	if err != nil {
		return err
	}
	report, err := store.VerifyProjectClose(ctx, manifest)
	if err != nil {
		return billingStorageError(err)
	}
	result := ProjectCloseEvidence{ProjectCloseReport: report, ManifestSHA256: digest}
	return writeCloseResult(output, result, report.Passed)
}

func readCloseManifest(path string, limit int, manifest any) (string, error) {
	raw, err := readBillingFile(path, limit)
	if err != nil {
		return "", billingStorageError(err)
	}
	if err := DecodeCloseManifest(raw, manifest); err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

func DecodeCloseManifest(raw []byte, manifest any) error {
	if err := checkBillingJSONObject(raw); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(manifest); err != nil {
		return billing.ErrInvalid
	}
	return nil
}

func writeCloseResult(output io.Writer, result any, passed bool) error {
	if err := json.NewEncoder(output).Encode(result); err != nil {
		return err
	}
	if !passed {
		return errors.New("billing close evidence did not pass")
	}
	return nil
}
