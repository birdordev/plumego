package main

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

func certificateCommand(ctx context.Context, action, profile, destination, id string, out *json.Encoder) error {
	switch action {
	case "certificate-self-sign":
		receipt, err := delivery.GenerateGatewaySelfSignedCertificate(profile, destination)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "certificate-import":
		receipt, err := delivery.ImportGatewayCertificate(profile, destination)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "certificate-binding-plan":
		if id == "" {
			return errors.New("certificate binding operation ID is required")
		}
		plan, err := localruntime.PlanSiteCertificateBinding(ctx, profile)
		if err != nil {
			return err
		}
		return out.Encode(localruntime.OperationInput{ID: id, Plan: plan})
	case "certificate-acme-plan":
		if id == "" {
			return errors.New("certificate automation operation ID is required")
		}
		plan, err := localruntime.PlanSiteCertificateACME(ctx, profile)
		if err != nil {
			return err
		}
		return out.Encode(localruntime.OperationInput{ID: id, Plan: plan})
	default:
		return errors.New("unsupported gateway certificate operation")
	}
}
