package cloudtest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"testing"
	"time"
)

type liveKubernetesReleaseProcess struct {
	binary, revision, dsn, baseURL string
	api                            rolloutAPI
}

func startLiveKubernetesRelease(t *testing.T, site *siteWriteFixture, binaryEnv string) liveKubernetesReleaseProcess {
	t.Helper()
	binary := os.Getenv(binaryEnv)
	if binary == "" {
		return liveKubernetesReleaseProcess{}
	}
	revision := cleanProcessRevision(t, binary)
	dsn := testSchemaProcessDSN(t, site.db)
	api := startRolloutAPI(t, binary, dsn, rolloutAddress(t))
	api.credential = summaryAdmin
	base := &url.URL{Scheme: "http", Host: api.address}
	site.api = httputil.NewSingleHostReverseProxy(base)
	return liveKubernetesReleaseProcess{binary: binary, revision: revision, dsn: dsn, baseURL: base.String(), api: api}
}

func (r liveKubernetesReleaseProcess) startWorker(t *testing.T, site siteWriteFixture) func() {
	t.Helper()
	if r.binary == "" {
		return startWorkloadScaleWorker(t, site.db, site.manifest)
	}
	env := append(rolloutProcessEnv(r.dsn, ""), "CLOUD_MANAGER_WORKER_PROFILES="+site.manifest, "CLOUD_MANAGER_WORKER_POOL=long")
	stop, _ := startRolloutProcess(t, r.binary, "worker", env)
	return stop
}

func (r liveKubernetesReleaseProcess) command(t *testing.T, profileEnv string, input []byte, args ...string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.binary, args...)
	cmd.Env = append(rolloutProcessEnv(r.dsn, ""), "CLOUD_MANAGER_API_URL="+r.baseURL,
		"CLOUD_MANAGER_API_TOKEN="+summaryAdmin)
	if profileEnv != "" {
		cmd.Env = append(cmd.Env, profileEnv)
	}
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.Output()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return output, fmt.Errorf("%w: %s", err, bytes.TrimSpace(exit.Stderr))
	}
	return output, err
}
