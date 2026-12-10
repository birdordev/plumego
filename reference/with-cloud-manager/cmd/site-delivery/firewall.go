package main

import (
	"context"
	"encoding/json"

	"with-cloud-manager/app/delivery"
)

func firewallCommand(ctx context.Context, action, profile string, out *json.Encoder) error {
	if action == "firewall-inventory" {
		inventory, err := delivery.ReadFirewallInventory(ctx, profile)
		if err != nil {
			return err
		}
		return out.Encode(inventory)
	}
	preview, err := delivery.PreviewFirewall(ctx, profile)
	if err != nil {
		return err
	}
	return out.Encode(preview)
}
