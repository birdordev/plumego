package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"with-cloud-manager/app/fleet"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: k3s-fleet plan|preflight|network-check|pxe|install-spec|install-confirm|install-reconcile|hosts|join|verify|capacity|accept|enroll|observe|publish|backup|upgrade-plan|upgrade|restore-plan|restore|retire-plan|retire|progress|drill-capture|drill-check|boot-id|reboot-plan|reboot -plan FILE")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	manifest := flags.String("plan", "", "fleet plan JSON")
	approval := flags.String("approve", "", "approved plan SHA-256")
	selection := flags.String("nodes", "", "comma-separated approved node selection")
	deployment := flags.String("deployment", "", "assigned PXE deployment ID")
	media := flags.String("media", "", "approved installer image file")
	attemptPath := flags.String("record-attempt", "", "new owner-only file to sync before submitting an installation receipt")
	format := flags.String("format", "json", "observation format: json or prometheus")
	knownHosts := flags.String("known-hosts", "", "absolute SSH host key pins")
	binary := flags.String("binary", "", "approved Linux k3s artifact")
	serverToken := flags.String("server-token", "", "owner-only server token file")
	agentToken := flags.String("agent-token", "", "owner-only agent token file")
	connectorID := flags.String("fleet-connector", "", "dedicated fleet observation connector ID")
	connectorToken := flags.String("connector-token", "", "owner-only project connector token file")
	maintenance := maintenanceOptions(flags)
	drills := addDrillFlags(flags)
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if *manifest == "" || flags.NArg() != 0 {
		return errors.New("-plan is required and positional arguments are not accepted")
	}
	plan, hash, err := fleet.ReadPlan(*manifest)
	if err != nil {
		return err
	}
	out := json.NewEncoder(os.Stdout)
	switch args[0] {
	case "plan":
		return out.Encode(struct {
			Digest string     `json:"sha256"`
			Plan   fleet.Plan `json:"plan"`
		}{hash, plan})
	case "network-check":
		report, err := fleet.CheckNetwork(ctx, plan)
		return errors.Join(out.Encode(report), err)
	case "drill-check":
		return drills.check(plan, *selection, out)
	case "install-spec", "install-confirm", "install-reconcile":
		if *approval != hash {
			return errors.New("approved plan digest mismatch")
		}
		nodes, err := plan.Select([]string{*selection}, 1)
		if err != nil {
			return err
		}
		cloud, err := configuredCloud(plan)
		if err != nil {
			return err
		}
		if args[0] == "install-spec" {
			spec, err := cloud.InstallSpec(ctx, plan, nodes[0], *deployment)
			if err != nil {
				return err
			}
			return out.Encode(spec)
		}
		if args[0] == "install-reconcile" {
			report, err := cloud.ReconcileInstallation(ctx, plan, nodes[0], *deployment, os.Stdin)
			return errors.Join(out.Encode(report), err)
		}
		ssh, err := fleet.NewSSH(plan.SSHUser, *knownHosts)
		if err != nil {
			return err
		}
		station := fleet.Station{Plan: plan, Remote: ssh}
		var result fleet.InstallConfirmation
		if *attemptPath != "" {
			result, err = station.ConfirmInstallationWithRecord(ctx, cloud, nodes[0], *deployment, *media, *attemptPath)
		} else {
			result, err = station.ConfirmInstallation(ctx, cloud, nodes[0], *deployment, *media)
		}
		return errors.Join(out.Encode(result), err)
	case "upgrade-plan", "restore-plan", "retire-plan", "reboot-plan":
		return maintenance.run(ctx, args[0], fleet.Station{Plan: plan}, out, hash, *approval, *selection, *binary, *serverToken)
	case "hosts", "verify", "join", "enroll", "accept", "capacity", "observe", "publish", "progress", "drill-capture", "boot-id", "backup", "upgrade", "restore", "retire", "reboot":
		ssh, err := fleet.NewSSH(plan.SSHUser, *knownHosts)
		if err != nil {
			return err
		}
		station := fleet.Station{Plan: plan, Remote: ssh}
		switch args[0] {
		case "backup", "upgrade", "restore", "retire", "reboot":
			return maintenance.run(ctx, args[0], station, out, hash, *approval, *selection, *binary, *serverToken)
		case "boot-id":
			nodes, err := plan.Select([]string{*selection}, 1)
			if err != nil {
				return err
			}
			id, err := station.BootID(ctx, nodes[0])
			if err != nil {
				return err
			}
			return out.Encode(map[string]string{"node": *selection, "boot_id": id})
		case "progress":
			cloud, err := configuredCloud(plan)
			if err != nil {
				return err
			}
			report, err := station.Progress(ctx, cloud)
			return errors.Join(out.Encode(report), err)
		case "drill-capture":
			if *drills.pdbProbeToken != "" && *approval != hash {
				return errors.New("PDB probe requires the approved plan digest")
			}
			return drills.capture(ctx, station, *connectorID, out)
		case "publish":
			if *approval != hash {
				return errors.New("approved plan digest mismatch")
			}
			saved, err := station.PublishObservation(ctx, os.Getenv("CLOUD_MANAGER_API_URL"), *connectorToken, *connectorID)
			return errors.Join(out.Encode(saved), err)
		case "observe":
			if *format != "prometheus" && *format != "json" {
				return errors.New("observation output must be json or prometheus")
			}
			report := station.Observe(ctx)
			if *format == "prometheus" {
				return report.Prometheus(os.Stdout)
			}
			return out.Encode(report)
		case "accept":
			if *approval != hash {
				return errors.New("approved plan digest mismatch")
			}
			report, err := station.CheckAcceptance(ctx)
			return errors.Join(out.Encode(report), err)
		case "capacity":
			report, err := station.Capacity(ctx)
			return errors.Join(out.Encode(report), err)
		case "hosts":
			report, err := station.Hosts(ctx, plan.Nodes)
			return errors.Join(out.Encode(report), err)
		case "verify":
			report, err := station.CheckDelivery(ctx)
			return errors.Join(out.Encode(report), err)
		}
		if *approval != hash {
			return errors.New("approved plan digest mismatch")
		}
		cloud, err := configuredCloud(plan)
		if err != nil {
			return err
		}
		if args[0] == "enroll" {
			if plan.Enrollment == nil {
				return errors.New("fleet plan does not specify enrollment")
			}
			report, err := station.Enroll(ctx, cloud, *plan.Enrollment, os.Getenv("CLOUD_MANAGER_API_URL"), *connectorToken)
			return errors.Join(out.Encode(report), err)
		}
		if plan.Network != nil {
			if _, err := fleet.CheckNetwork(ctx, plan); err != nil {
				return err
			}
		}
		nodes, err := plan.Select(strings.Split(*selection, ","), 4)
		if err != nil {
			return err
		}
		for _, node := range nodes {
			if err := cloud.Installed(ctx, plan, node); err != nil {
				return fmt.Errorf("%s: %w", node.Name, err)
			}
		}
		for _, node := range nodes {
			token := *serverToken
			if node.Role == "agent" {
				token = *agentToken
			}
			if err := station.Join(ctx, node, *binary, token, *agentToken); err != nil {
				return fmt.Errorf("%s: %w", node.Name, err)
			}
			if err := out.Encode(map[string]string{"node": node.Name, "state": "service_started"}); err != nil {
				return err
			}
		}
		return nil
	case "preflight", "pxe":
	default:
		return errors.New("unknown k3s-fleet command")
	}
	if plan.Network != nil {
		if _, err := fleet.CheckNetwork(ctx, plan); err != nil {
			return err
		}
	}
	cloud, err := configuredCloud(plan)
	if err != nil {
		return err
	}
	if args[0] == "preflight" {
		report, err := cloud.Preflight(ctx, plan, plan.Nodes, time.Now())
		return errors.Join(out.Encode(report), err)
	}
	if *approval != hash {
		return errors.New("approved plan digest mismatch")
	}
	nodes, err := plan.Select(strings.Split(*selection, ","), 4)
	if err != nil {
		return err
	}
	progress, err := cloud.AdvanceBatch(ctx, plan, nodes)
	return errors.Join(out.Encode(progress), err)
}

func configuredCloud(plan fleet.Plan) (fleet.Cloud, error) {
	return fleet.NewCloud(plan, os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), nil)
}
