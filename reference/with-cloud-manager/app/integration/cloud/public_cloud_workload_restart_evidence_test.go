package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func verifyRestartEvidence(t *testing.T, db *sql.DB, fixture *restartFixture, op operations.Operation, profilesPath, actor string) {
	t.Helper()
	project := identity.Scope{Tenant: "tenant", Project: "project"}
	if !cloudmanager.ValidCommand([]string{"verify-workload-restart", project.Tenant, project.Project, op.ID}) {
		t.Fatal("missing restart evidence command")
	}
	var output bytes.Buffer
	collect := func() error {
		output.Reset()
		return cloud.RunWorkloadRestartEvidence(t.Context(), operations.NewStore(db), project, actor, profilesPath, op.ID, &output)
	}
	if err := collect(); err == nil || output.Len() != 0 || fixture.versionReads.Load() != 0 {
		t.Fatal("non-admin collected restart evidence")
	}
	setRole := func(role string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), `UPDATE cmp_memberships SET role=$1, revision=revision+1
			WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator')`, role); err != nil {
			t.Fatal(err)
		}
	}
	setRole("admin")
	if err := collect(); err != nil {
		t.Fatalf("collect post-terminal convergence: %v", err)
	}
	var report operations.WorkloadRestartEvidenceReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil || !report.Passed || report.Intent != *op.WorkloadRestartIntent ||
		report.KubernetesGitVersion != restartEvidenceGitVersion || report.ClusterVersion.Version != op.WorkloadRestartIntent.KubernetesVersion ||
		report.Observation == nil || !report.Observation.MatchesRestart(op.WorkloadRestartIntent.WorkloadRestartChange, op.ID) || fixture.versionReads.Load() != 2 {
		t.Fatalf("incomplete restart proof: %+v %v", report, err)
	}
	for _, private := range []string{actor, workloadBearer, restartWriterBearer, workloadValue} {
		if strings.Contains(output.String(), private) {
			t.Fatal("restart evidence disclosed a credential or arbitrary workload value")
		}
	}
	fixture.versionChanged.Store(true)
	if err := collect(); err == nil || fixture.versionReads.Load() != 4 {
		t.Fatal("restart evidence accepted a changing Kubernetes version")
	}
	fixture.versionChanged.Store(false)
	revoke := func() { setRole("operator") }
	fixture.nextRead.Store(&revoke)
	if err := collect(); err == nil || output.Len() != 0 {
		t.Fatal("restart evidence survived an authorization change during observation")
	}
}
