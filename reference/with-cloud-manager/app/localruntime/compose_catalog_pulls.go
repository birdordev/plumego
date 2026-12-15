package localruntime

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"with-cloud-manager/app/delivery"
)

const composeImagePreparationFailed = "compose_image_preparation_failed"

func composeActionMayPull(action string) bool {
	return action == "install" || action == "recreate" || action == "rollback"
}

func (cfg collectorConfig) bindComposeRegistries(entry composeCatalogEntry, app delivery.Application) (composeCatalogEntry, error) {
	bindings, err := cfg.RegistryProfiles.resolve(entry.RegistryRefs, entry.RegistryCredentials)
	if err != nil {
		return composeCatalogEntry{}, err
	}
	entry.RegistryCredentials = bindings
	if !entry.bindsComposeImages(app) {
		return composeCatalogEntry{}, errRegistryCredential
	}
	return entry, nil
}

func (entry composeCatalogEntry) bindsComposeImages(app delivery.Application) bool {
	if len(entry.RegistryCredentials) == 0 {
		return true
	}
	authorities := map[string]bool{registryAuthority(app.Image): true}
	if app.Database != nil {
		authorities[registryAuthority(app.Database.Image)] = true
	}
	if app.LNMP != nil {
		authorities[registryAuthority(app.LNMP.PHPImage)] = true
	}
	for authority := range entry.RegistryCredentials {
		if authority == "" || !authorities[authority] {
			return false
		}
	}
	return true
}

type composePreparedPull struct {
	reference      string
	credentialFile string
}

func (entry composeCatalogEntry) prepareImagePulls(images []composeCatalogImage, pending []string) ([]composePreparedPull, error) {
	var pulls []composePreparedPull
	seen := make(map[string]bool, len(pending))
	for _, image := range images {
		if !slices.Contains(pending, image.Service) || seen[image.Reference] {
			continue
		}
		authority := registryAuthority(image.Reference)
		path := entry.RegistryCredentials[authority]
		if _, err := readRegistryCredential(authority, path); err != nil {
			return nil, errors.Join(ErrConflict, err)
		}
		seen[image.Reference] = true
		pulls = append(pulls, composePreparedPull{image.Reference, path})
	}
	return pulls, nil
}

func (pull composePreparedPull) authorization() (string, error) {
	credential, err := readRegistryCredential(registryAuthority(pull.reference), pull.credentialFile)
	if err != nil {
		return "", err
	}
	return credential.authorization()
}

func runComposeCatalogImagePulls(ctx context.Context, profile ComposeProfile, client *http.Client,
	manifest composeCatalogManifest, raw []byte, before composeCatalogDependencies, pulls []composePreparedPull, authorize operationGate,
) (composeCatalogDependencies, bool, error) {
	dispatched := false
	engine := resourceEngine{client: client}
	for _, pull := range pulls {
		if err := profile.verifyEngine(ctx, client); err != nil {
			return composeCatalogDependencies{}, dispatched, operationError("engine", err)
		}
		if err := authorize(ctx); err != nil {
			return composeCatalogDependencies{}, dispatched, operationError("authorization", err)
		}
		auth, err := pull.authorization()
		if err != nil {
			return composeCatalogDependencies{}, dispatched, operationError("registry_auth", err)
		}
		dispatched = true
		if err := engine.pullImage(ctx, pull.reference, auth); err != nil {
			return composeCatalogDependencies{}, dispatched, operationError("image_pull", err)
		}
	}
	deps, err := observeComposeCatalogDependencies(ctx, client, manifest, raw)
	if err != nil || !deps.readyAfterPull(before) {
		return composeCatalogDependencies{}, dispatched, operationError("readback", errors.Join(ErrConflict, err))
	}
	return deps, dispatched, nil
}
