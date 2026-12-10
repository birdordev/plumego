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
		return errors.New("usage: k3s-fleet plan|preflight|pxe -plan FILE")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	manifest := flags.String("plan", "", "fleet plan JSON")
	approval := flags.String("approve", "", "approved plan SHA-256")
	selection := flags.String("nodes", "", "comma-separated approved node selection")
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
	case "preflight", "pxe":
	default:
		return errors.New("unknown k3s-fleet command")
	}
	cloud, err := fleet.NewCloud(plan, os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), nil)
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
