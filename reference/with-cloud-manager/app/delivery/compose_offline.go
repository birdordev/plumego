package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"with-cloud-manager/app/delivery/oci"
)

type OfflineComposeReceipt struct {
	Bundle       ComposeBundle     `json:"bundle"`
	Import       oci.ImportReport  `json:"import"`
	SourceImages map[string]string `json:"source_images"`
}

type OfflineComposeImport struct {
	Layout      string
	Root        string
	MaxBytes    int64
	Platform    oci.Platform
	Destination oci.Destination
}

func (input OfflineComposeImport) Prepare(ctx context.Context, app Application, target ComposeTarget) (OfflineComposeReceipt, error) {
	if err := app.Validate(); err != nil {
		return OfflineComposeReceipt{}, err
	}
	source := make(map[string]string, 3)
	expected := make([]string, 0, 3)
	reference := func(original string) string {
		_, digest, _ := strings.Cut(original, "@")
		mirror := input.Destination.Authority + "/" + input.Destination.Repository + "@" + digest
		source[original] = mirror
		expected = append(expected, digest)
		return mirror
	}
	app.Image = reference(app.Image)
	if app.Database != nil {
		db := *app.Database
		db.Image = reference(db.Image)
		app.Database = &db
	}
	if app.LNMP != nil {
		lnmp := *app.LNMP
		lnmp.PHPImage = reference(lnmp.PHPImage)
		app.LNMP = &lnmp
	}
	bundle, files, err := prepareComposeBundle(app, target, input.Root)
	if err != nil {
		return OfflineComposeReceipt{}, err
	}
	dir := filepath.Dir(bundle.Profile)
	if _, err := os.Lstat(dir); err == nil {
		if err := compareBundle(dir, files); err != nil {
			return OfflineComposeReceipt{}, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return OfflineComposeReceipt{}, err
	}
	report, err := oci.Import(ctx, input.Layout, expected, input.Platform, input.MaxBytes, input.Destination)
	if err != nil {
		return OfflineComposeReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return OfflineComposeReceipt{}, err
	}
	if err := publishBundle(input.Root, dir, files); err != nil {
		return OfflineComposeReceipt{}, err
	}
	return OfflineComposeReceipt{Bundle: bundle, Import: report, SourceImages: source}, nil
}
