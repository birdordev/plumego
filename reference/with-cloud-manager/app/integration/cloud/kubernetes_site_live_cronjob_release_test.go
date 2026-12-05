package cloudtest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const liveCronJobReleaseBinaryEnv = "CLOUD_MANAGER_TEST_CRONJOB_RELEASE_BINARY"

type liveCronJobRelease struct {
	binary, revision, dsn, baseURL string
	api                            rolloutAPI
}

type liveCronJobEvidence struct {
	report operations.CronJobSuspensionEvidenceReport
	raw    []byte
}

func startLiveCronJobRelease(t *testing.T, site *siteWriteFixture) liveCronJobRelease {
	t.Helper()
	binary := os.Getenv(liveCronJobReleaseBinaryEnv)
	if binary == "" {
		return liveCronJobRelease{}
	}
	revision := cleanProcessRevision(t, binary)
	dsn := testSchemaProcessDSN(t, site.db)
	api := startRolloutAPI(t, binary, dsn, rolloutAddress(t))
	api.credential = summaryAdmin
	base := &url.URL{Scheme: "http", Host: api.address}
	site.api = httputil.NewSingleHostReverseProxy(base)
	return liveCronJobRelease{binary: binary, revision: revision, dsn: dsn, baseURL: base.String(), api: api}
}

func (r liveCronJobRelease) startWorker(t *testing.T, site siteWriteFixture) func() {
	t.Helper()
	if r.binary == "" {
		return startWorkloadScaleWorker(t, site.db, site.manifest)
	}
	env := append(rolloutProcessEnv(r.dsn, ""), "CLOUD_MANAGER_WORKER_PROFILES="+site.manifest, "CLOUD_MANAGER_WORKER_POOL=long")
	stop, _ := startRolloutProcess(t, r.binary, "worker", env)
	return stop
}

func (r liveCronJobRelease) command(t *testing.T, profiles string, input []byte, args ...string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.binary, args...)
	cmd.Env = append(rolloutProcessEnv(r.dsn, ""), "CLOUD_MANAGER_API_URL="+r.baseURL,
		"CLOUD_MANAGER_API_TOKEN="+summaryAdmin, "CLOUD_MANAGER_WORKER_PROFILES="+profiles)
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.Output()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return output, fmt.Errorf("%w: %s", err, bytes.TrimSpace(exit.Stderr))
	}
	return output, err
}

func (r liveCronJobRelease) verify(t *testing.T, from time.Time, cluster, gitVersion string, pause, resume liveCronJobEvidence,
	restored liveCronJobSuspensionState, writes, dropped int32,
) {
	t.Helper()
	if pause.report.Cluster != cluster || resume.report.Cluster != cluster ||
		pause.report.KubernetesGitVersion != gitVersion || resume.report.KubernetesGitVersion != gitVersion {
		t.Fatal("候选采证未匹配测试站点的身份和版本")
	}
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	archive := reclaimReleaseArchive{dir: t.TempDir()}
	cases, selection := r.releaseRecords(t, archive, pause, resume, restored, writes, dropped)
	policy := map[string]any{
		"version": 1, "tenant": "tenant", "project": "finance", "environment": "isolated-k3s",
		"api_base": r.baseURL, "revision": r.revision, "reviewer_public_key": hex.EncodeToString(public),
		"from": from, "until": time.Now().UTC().Truncate(time.Microsecond),
		"require_api_revision": true, "require_worker_revision": true, "cases": cases,
		"cronjob_suspension_pairs": []map[string]string{{"name": "acceptance-cronjob", "pause_case": "pause", "resume_case": "resume"}},
	}
	policyRef := archive.write(t, "policy.json", marshalReclaimReleaseJSON(t, policy))
	flags := []string{"tenant", "finance", "--policy", filepath.Join(archive.dir, policyRef["path"]), "--artifacts", archive.dir}
	input := marshalReclaimReleaseJSON(t, map[string]any{"version": 1, "cases": selection})
	prepared, err := r.command(t, "", input, append([]string{"operations", "prepare-release-evidence"}, flags...)...)
	if err != nil {
		t.Fatalf("真实账本的待签归档准备失败: %v", err)
	}
	signature := archive.write(t, "signature", ed25519.Sign(private, prepared))
	verify := append([]string{"operations", "verify-release"}, flags...)
	verify = append(verify, "--signature", filepath.Join(archive.dir, signature["path"]))

	report, err := r.command(t, "", prepared, verify...)
	if err != nil {
		t.Fatalf("真实 K3s 调度配对验签失败: %v", err)
	}
	assertLiveCronJobReleaseResult(t, report, pause.report.Operation, resume.report.Operation, true)

	archive.write(t, "pause-observation.json", append(bytes.Clone(pause.raw), '\n'))
	report, err = r.command(t, "", prepared, verify...)
	if err == nil {
		t.Fatal("签名覆盖的暂停报告内容变化后仍通过验签")
	}
	assertLiveCronJobReleaseResult(t, report, pause.report.Operation, resume.report.Operation, false)
}

func (r liveCronJobRelease) releaseRecords(t *testing.T, archive reclaimReleaseArchive, pause, resume liveCronJobEvidence,
	restored liveCronJobSuspensionState, writes, dropped int32,
) (cases, selection []map[string]any) {
	t.Helper()
	for _, entry := range []struct {
		name     string
		evidence liveCronJobEvidence
	}{{"pause", pause}, {"resume", resume}} {
		obs := entry.evidence.report
		job := map[string]any{"cluster_id": obs.Cluster, "uid": obs.Intent.UID, "namespace": obs.Intent.Namespace,
			"name": obs.Intent.Name, "suspended": obs.Intent.Suspended}
		cases = append(cases, map[string]any{"name": entry.name, "provider": provider.KubernetesSite, "account": obs.Account,
			"region": obs.Region, "action": "set-cronjob-suspension", "expected_status": "succeeded", "resource_kind": provider.KubernetesCluster,
			"provider_api_version": obs.KubernetesGitVersion, "cronjob_suspension": job})
		status, events, err := r.api.request(t.Context(), http.MethodGet, projectBudgetRoot+"/operations/"+obs.Operation+"/events", "", nil)
		if err != nil || status != http.StatusOK {
			t.Fatalf("候选 API 读取真实操作事件失败: status=%d error=%v", status, err)
		}
		load := map[string]any{"operation_id": obs.Operation, "cronjob": job, "expected_patches_per_action": 1,
			"observed_patches": writes, "dropped_receipts": dropped}
		rollback := map[string]any{"source_operation_id": obs.Operation, "restored_by": resume.report.Operation, "cronjob": restored}
		selection = append(selection, map[string]any{
			"name": entry.name, "operation_id": obs.Operation, "asset_id": obs.Cluster, "provider_api_version": obs.KubernetesGitVersion,
			"load_profile":       archive.write(t, entry.name+"-load.json", marshalReclaimReleaseJSON(t, load)),
			"raw_result":         archive.write(t, entry.name+"-events.json", events),
			"rollback":           archive.write(t, entry.name+"-rollback.json", marshalReclaimReleaseJSON(t, rollback)),
			"cronjob_suspension": archive.write(t, entry.name+"-observation.json", entry.evidence.raw),
			"failures": map[string]int{"cross_tenant_leaks": 0, "unintended_deletions": 0, "accepted_lost": 0,
				"duplicate_effects": 0, "stale_writer_success": 0},
		})
	}
	return cases, selection
}

func assertLiveCronJobReleaseResult(t *testing.T, raw []byte, pause, resume string, wantPass bool) {
	t.Helper()
	var result struct {
		Passed bool `json:"passed"`
		Cases  []struct {
			Operation string   `json:"operation_id"`
			Issues    []string `json:"issues"`
			Passed    bool     `json:"passed"`
			Resume    *struct {
				Operation string `json:"operation_id"`
				Passed    bool   `json:"passed"`
			} `json:"cronjob_resume"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("无法解析候选验签报告: %v", err)
	}
	if result.Passed != wantPass || len(result.Cases) != 2 || result.Cases[0].Operation != pause ||
		result.Cases[1].Operation != resume || !result.Cases[1].Passed {
		t.Fatalf("候选验签结果与现场操作不符: %+v", result)
	}
	first := result.Cases[0]
	if first.Passed != wantPass || first.Resume == nil || first.Resume.Passed != wantPass || first.Resume.Operation != resume {
		t.Fatalf("候选验签未正确报告暂停和恢复的配对状态: %+v", first)
	}
	if !wantPass && !slices.Contains(first.Issues, "cronjob_suspension_artifact_unverified") {
		t.Fatalf("应明确报告签名归档内容变化: %s", strings.Join(first.Issues, ", "))
	}
}
