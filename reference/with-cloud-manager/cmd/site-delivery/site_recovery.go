package main

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
)

func siteRecoveryPointCommand(ctx context.Context, command, profile, repository, id, fingerprint string, out *json.Encoder) error {
	var receipt delivery.SiteRecoveryReceipt
	var err error
	switch command {
	case "site-recovery-point-record":
		receipt, err = delivery.RecordSiteRecoveryPoint(ctx, profile)
	case "site-recovery-point-verify":
		receipt, err = delivery.VerifySiteRecoveryPoint(ctx, repository, id, fingerprint)
	case "site-recovery-point-retire":
		receipt, err = delivery.RetireSiteRecoveryPoint(ctx, repository, id, fingerprint)
	default:
		return errors.New("unknown site recovery point command")
	}
	if err != nil {
		return err
	}
	return out.Encode(receipt)
}
