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
	raw, err := readBillingFile(args[1], 32<<10)
	if err != nil {
		return billingStorageError(err)
	}
	var manifest billing.CloseManifest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil || decoder.Decode(new(any)) != io.EOF {
		return billing.ErrInvalid
	}
	report, err := store.VerifyClose(ctx, manifest)
	if err != nil {
		return billingStorageError(err)
	}
	digest := sha256.Sum256(raw)
	result := struct {
		billing.CloseReport
		ManifestSHA256 string `json:"manifest_sha256"`
	}{CloseReport: report, ManifestSHA256: hex.EncodeToString(digest[:])}
	if err := json.NewEncoder(output).Encode(result); err != nil {
		return err
	}
	if !report.Passed {
		return errors.New("billing close evidence did not pass")
	}
	return nil
}
