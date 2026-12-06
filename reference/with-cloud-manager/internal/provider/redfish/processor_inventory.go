package redfish

import (
	"cmp"
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	"with-cloud-manager/internal/provider"
)

type processorMember struct {
	inventoryResource
	ProcessorType string
	Socket        string
	Status        struct {
		State        string
		Health       string
		HealthRollup string
	}
}

func (c *Client) discoverProcessors(ctx context.Context, parent *url.URL, advertised json.RawMessage) (*provider.BareMetalProcessors, error) {
	root, err := c.inventoryChildResource(parent, advertised, "Processors")
	if err != nil || root == nil {
		return nil, err
	}
	members, err := c.inventoryMembers(ctx, root, "ProcessorCollection", provider.MaxBareMetalProcessorMembers)
	if err != nil {
		return nil, err
	}
	summary := &provider.BareMetalProcessors{Members: len(members)}
	sockets := make(map[string]struct{}, len(members))
	for _, target := range members {
		var member processorMember
		if err := c.get(ctx, target, &member); err != nil {
			return nil, err
		}
		if !c.inventoryResourceMatches(member.inventoryResource, target, "Processor") {
			return nil, invalidResponse()
		}
		socket := strings.TrimSpace(member.Socket)
		if member.ProcessorType == "CPU" && provider.ValidBareMetalProcessorSocket(socket) {
			key := strings.ToLower(socket)
			if _, found := sockets[key]; found {
				return nil, invalidResponse()
			}
			sockets[key] = struct{}{}
		} else {
			socket = ""
		}
		summarizeProcessor(summary, member, socket)
	}
	slices.SortFunc(summary.FaultSockets, func(a, b provider.BareMetalProcessorFault) int {
		return cmp.Compare(a.Socket, b.Socket)
	})
	return summary, nil
}

func summarizeProcessor(summary *provider.BareMetalProcessors, member processorMember, socket string) {
	switch member.ProcessorType {
	case "CPU":
	case "Accelerator", "Core", "DSP", "FPGA", "GPU", "OEM", "Partition", "Thread":
		summary.Other++
		return
	default:
		summary.Unclassified++
		return
	}
	switch member.Status.State {
	case "Absent":
		summary.Absent++
	case "Enabled", "Disabled", "StandbyOffline", "StandbySpare", "InTest", "Starting", "UnavailableOffline", "Deferring", "Quiesced", "Updating", "Qualified", "Degraded":
		summary.Installed++
		summarizeProcessorHealth(summary, hardwareHealth(member.Status.Health, member.Status.HealthRollup), socket)
	default:
		summary.Unclassified++
	}
}

func summarizeProcessorHealth(summary *provider.BareMetalProcessors, health, socket string) {
	switch health {
	case "ok":
		summary.Healthy++
	case "warning":
		summary.Warning++
	case "critical":
		summary.Critical++
	default:
		summary.UnknownHealth++
	}
	if socket != "" && (health == "warning" || health == "critical") {
		summary.FaultSockets = append(summary.FaultSockets, provider.BareMetalProcessorFault{Socket: socket, Health: health})
	}
}
