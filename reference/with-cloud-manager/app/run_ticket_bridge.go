package app

import (
	"context"

	bridgehttp "with-cloud-manager/app/handlers/ticketbridge"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/app/services/ticketbridge"
)

type ticketBridgeProfile struct {
	ticketbridge.Config
	bridgehttp.SigningConfig
	webhookListenerConfig
}

func runTicketBridge(ctx context.Context, path string) error {
	var profile ticketBridgeProfile
	if err := cloud.LoadPrivateProfile(path, &profile); err != nil {
		return err
	}
	if !profile.valid() {
		return ticketbridge.ErrConfig
	}
	service, err := ticketbridge.New(profile.Config, nil)
	if err != nil {
		return err
	}
	handler, err := bridgehttp.New(service, profile.SigningConfig)
	if err != nil {
		return err
	}
	return serveWebhookListener(ctx, handler, profile.webhookListenerConfig, "change ticket bridge")
}
