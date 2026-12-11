package main

import (
	"context"
	"encoding/json"

	"with-cloud-manager/app/delivery"
)

func nativeLNMPInstallCommand(ctx context.Context, action, packages, bootstrap, fingerprint string, out *json.Encoder) error {
	switch action {
	case "native-lnmp-db-init":
		result, err := delivery.InitializeNativeLNMPDatabase(ctx, bootstrap)
		if err != nil {
			return err
		}
		return out.Encode(result)
	case "native-lnmp-package-plan":
		result, err := delivery.PlanNativeLNMPPackages(ctx, packages)
		if err != nil {
			return err
		}
		return out.Encode(result)
	default:
		result, err := delivery.ApplyNativeLNMPPackages(ctx, packages, fingerprint)
		if err != nil {
			return err
		}
		return out.Encode(result)
	}
}
