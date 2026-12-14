package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/delivery/oci"
	"with-cloud-manager/app/localruntime"
)

func composeOfflineImportCommand(ctx context.Context, args []string, out *json.Encoder) error {
	var input delivery.OfflineComposeImport
	var registry localruntime.OfflineComposeRegistry
	cmd := flag.NewFlagSet("compose-offline-import", flag.ContinueOnError)
	appFile := cmd.String("app", "", "approved application JSON containing the original digest references")
	targetFile := cmd.String("target", "", "private runtime target JSON")
	timeout := cmd.Duration("timeout", 45*time.Minute, "time limit for validation and import")
	cmd.StringVar(&input.Layout, "layout", "", "absolute owner-only OCI image layout")
	cmd.StringVar(&input.Root, "root", "", "private versioned bundle directory")
	cmd.Int64Var(&input.MaxBytes, "max-bytes", 64<<30, "maximum bytes of distinct input blobs and manifests")
	cmd.StringVar(&registry.Authority, "registry", "", "site TLS registry host or host:port")
	cmd.StringVar(&registry.Repository, "repository", "", "site registry repository for the imported application")
	cmd.StringVar(&registry.CredentialFile, "registry-credential", "", "private registry basic authentication profile")
	cmd.StringVar(&registry.CAFile, "registry-ca", "", "owner-only PEM certificate trust bundle")
	if err := cmd.Parse(args); err != nil {
		return err
	}
	if cmd.NArg() != 0 || *timeout <= 0 || input.MaxBytes <= 0 || input.MaxBytes > oci.MaxImportBytes {
		return errors.New("invalid offline import arguments")
	}
	var app delivery.Application
	if err := delivery.DecodeFile(*appFile, &app); err != nil {
		return err
	}
	var target delivery.ComposeTarget
	if err := delivery.DecodeFile(*targetFile, &target); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	receipt, err := localruntime.PrepareOfflineCompose(ctx, input, registry, app, target)
	if err != nil {
		return err
	}
	return out.Encode(receipt)
}
