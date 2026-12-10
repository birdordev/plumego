package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"with-cloud-manager/app/delivery"
)

func firewallChangeCommand(ctx context.Context, action, profile, guard, location, attempt, planned, applied string, out *json.Encoder) error {
	var change delivery.FirewallChange
	var err error
	switch action {
	case "firewall-apply":
		binary, err := os.Executable()
		if err != nil {
			return err
		}
		binary, err = filepath.EvalSymlinks(binary)
		if err != nil {
			return err
		}
		change, err = delivery.ApplyFirewallChange(ctx, profile, guard, planned, binary)
		return writeFirewallChange(out, change, err)
	case "firewall-change-status":
		change, err = delivery.FirewallChangeStatus(ctx, location)
	case "firewall-confirm":
		change, err = delivery.ConfirmFirewallChange(ctx, location, attempt, applied)
	case "firewall-rollback":
		change, err = delivery.RollbackExpiredFirewallChange(ctx, location, attempt)
	default:
		return errors.New("unsupported firewall change command")
	}
	return writeFirewallChange(out, change, err)
}

func writeFirewallChange(out *json.Encoder, change delivery.FirewallChange, err error) error {
	if change.Attempt == "" {
		return err
	}
	return errors.Join(out.Encode(change), err)
}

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
