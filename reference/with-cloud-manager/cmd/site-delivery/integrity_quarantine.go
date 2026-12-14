package main

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
)

func integrityQuarantineCommand(ctx context.Context, action, profile, vault, id, path, digest, destination string, out *json.Encoder) error {
	var result delivery.IntegrityQuarantineReceipt
	var err error
	switch action {
	case "integrity-quarantine":
		result, err = delivery.QuarantineSiteFile(ctx, profile, vault, id, path, digest)
	case "integrity-quarantine-status":
		result, err = delivery.ReadSiteQuarantine(ctx, profile, vault, id)
	case "integrity-quarantine-export":
		result, err = delivery.ExportSiteQuarantine(ctx, profile, vault, id, destination)
	}
	if result.ID == "" {
		return err
	}
	return errors.Join(out.Encode(result), err)
}
