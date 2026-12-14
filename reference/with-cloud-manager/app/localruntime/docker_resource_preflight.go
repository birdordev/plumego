package localruntime

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/identity"
)

const DockerResourcePreflightMigration = "0426_local_docker_resource_preflights"
const dockerResourceSegment = "docker-resources"

type dockerResourcePreflightInput PodmanPreflightInput

func (i dockerResourcePreflightInput) preflightID() string { return i.ID }
func (i dockerResourcePreflightInput) valid() bool         { return PodmanPreflightInput(i).valid() }
func (i dockerResourcePreflightInput) matches(catalog PodmanTargets) bool {
	return PodmanPreflightInput(i).matches(catalog)
}
func (i dockerResourcePreflightInput) matchesPlan(plan OperationPlan) bool {
	return plan.Kind == dockerResourceKind && plan.Target == i.Profile && plan.ArtifactSHA256 == i.Generation &&
		plan.Action == i.Action && plan.Resource == i.Resource && plan.valid()
}
func (i dockerResourcePreflightInput) matchesCatalogPlan(catalog PodmanTargets, _ OperationPlan) bool {
	return i.matches(catalog)
}

func dockerResourcePreflights() connectorPreflights[PodmanTargets, dockerResourcePreflightInput] {
	return connectorPreflights[PodmanTargets, dockerResourcePreflightInput]{
		table: "cmp_local_docker_resource_preflights", catalog: "docker_resource_targets", events: "local_docker_resource_preflight_",
	}
}

func dockerResourcePreflightHTTP() connectorPreflightHTTP[PodmanTargets, dockerResourcePreflightInput] {
	return connectorPreflightHTTP[PodmanTargets, dockerResourcePreflightInput]{
		preflights: dockerResourcePreflights(), segment: dockerResourceSegment,
		operationName: "DockerResource", description: "Docker image, network and volume operations",
		requestFields: []string{"id", "profile", "generation", "action", "resource"},
		catalogLimit:  48 << 10, receiptLimit: localOperationPlanLimit,
	}
}

func checkEngineResourceCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, plan OperationPlan) error {
	readCatalog := dockerResourcePreflights().readCatalog
	if plan.Kind == podmanResourceKind {
		readCatalog = podmanPreflights().readCatalog
	}
	catalog, err := readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	input := PodmanPreflightInput{Profile: plan.Target, Generation: plan.ArtifactSHA256, Action: plan.Action, Resource: plan.Resource}
	if !input.matches(catalog) {
		return ErrConflict
	}
	return nil
}

func PruneDockerResourcePreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return dockerResourcePreflights().prune(ctx, tx, tenant, project)
}
