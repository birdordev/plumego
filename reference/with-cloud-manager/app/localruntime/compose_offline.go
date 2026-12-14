package localruntime

import (
	"context"
	"crypto/x509"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/delivery/oci"
)

type OfflineComposeRegistry struct {
	Authority      string
	Repository     string
	CredentialFile string
	CAFile         string
}

func PrepareOfflineCompose(ctx context.Context, input delivery.OfflineComposeImport, registry OfflineComposeRegistry,
	app delivery.Application, target delivery.ComposeTarget,
) (delivery.OfflineComposeReceipt, error) {
	if registry.Authority == "" || registryAuthority(registry.Authority+"/image") != registry.Authority ||
		!oci.ValidRepository(registry.Repository) {
		return delivery.OfflineComposeReceipt{}, errors.New("explicit site registry and repository required")
	}
	if err := target.Validate(); err != nil {
		return delivery.OfflineComposeReceipt{}, err
	}
	input.Destination = oci.Destination{Authority: registry.Authority, Repository: registry.Repository}
	if registry.CredentialFile != "" {
		credential, err := readRegistryCredential(registry.Authority, registry.CredentialFile)
		if err != nil {
			return delivery.OfflineComposeReceipt{}, err
		}
		input.Destination.Username, input.Destination.Password = credential.Username, credential.Password
	}
	if registry.CAFile != "" {
		pem, err := privateFile(registry.CAFile, 1<<20)
		if err != nil {
			return delivery.OfflineComposeReceipt{}, errors.New("cannot read protected site registry CA file")
		}
		input.Destination.Roots = x509.NewCertPool()
		if !input.Destination.Roots.AppendCertsFromPEM(pem) {
			return delivery.OfflineComposeReceipt{}, errors.New("invalid site registry CA file")
		}
	}
	platform, err := offlineEnginePlatform(ctx, target)
	if err != nil {
		return delivery.OfflineComposeReceipt{}, err
	}
	input.Platform = platform
	return input.Prepare(ctx, app, target)
}

func offlineEnginePlatform(ctx context.Context, target delivery.ComposeTarget) (oci.Platform, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	client, closeClient, err := localDockerClient(target.Socket)
	if err != nil {
		return oci.Platform{}, err
	}
	defer closeClient()
	profile := ComposeProfile{Runtime: target.Runtime, EngineID: target.EngineID}
	if err := profile.verifyEngine(ctx, client); err != nil {
		return oci.Platform{}, err
	}
	var info struct{ OSType, Architecture string }
	if err := dockerGet(ctx, client, "http://docker", "/info", "", &info); err != nil {
		return oci.Platform{}, err
	}
	if info.OSType != "linux" || info.Architecture == "" {
		return oci.Platform{}, errors.New("unsupported site engine platform")
	}
	arch := info.Architecture
	switch arch {
	case "x86_64":
		arch = "amd64"
	case "aarch64":
		arch = "arm64"
	case "i386", "i686":
		arch = "386"
	case "armv7l", "armv6l":
		arch = "arm"
	}
	return oci.Platform{OS: info.OSType, Architecture: arch}, nil
}
