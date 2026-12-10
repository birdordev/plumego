package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"time"

	"with-cloud-manager/internal/provider/kubernetes"
)

const KubernetesReleaseUsage = "local-kubernetes plan PROFILE TARGET VERSION {deploy,rollback}"

type kubernetesRelease struct {
	Target        string `json:"target"`
	Version       string `json:"version"`
	Site          string `json:"site"`
	WriterProfile string `json:"writer_profile"`
	Namespace     string `json:"namespace"`
	Deployment    string `json:"deployment"`
	Container     string `json:"container"`
	Image         string `json:"image"`
}

func (r kubernetesRelease) coordinates() kubernetes.DeploymentTarget {
	return kubernetes.DeploymentTarget{Namespace: r.Namespace, Name: r.Deployment, Container: r.Container}
}

var errRelease = errors.New("cannot verify approved Kubernetes application release")

type releaseEnvironment struct {
	release kubernetesRelease
	reader  kubernetesSource
	writer  kubernetesSource
}

func ValidKubernetesReleaseCommand(args []string) bool {
	return len(args) == 5 && args[0] == "plan" && cleanAbsolute(args[1]) &&
		validLabel.MatchString(args[2]) && validLabel.MatchString(args[3]) &&
		(args[4] == "deploy" || args[4] == "rollback")
}

func RunKubernetesRelease(ctx context.Context, args []string, output io.Writer) error {
	if !ValidKubernetesReleaseCommand(args) {
		return ErrInvalid
	}
	cfg, err := readCollectorConfig(args[1])
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	plan := OperationPlan{Kind: "kubernetes-release", Target: args[2], Version: args[3], Action: args[4]}
	env, err := loadReleaseEnvironment(cfg, plan)
	if err != nil {
		return err
	}
	reader, err := kubernetes.NewClient(env.reader.Config)
	if err != nil {
		return errRelease
	}
	defer reader.CloseIdleConnections()
	current, err := reader.ReadDeploymentRelease(ctx, env.release.coordinates())
	if err != nil {
		return errRelease
	}
	approved, err := env.plan(plan, current.UID, digest([]byte(current.Image)))
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(approved)
}

func loadReleaseEnvironment(cfg collectorConfig, plan OperationPlan) (releaseEnvironment, error) {
	var env releaseEnvironment
	for _, path := range cfg.KubernetesReleases {
		raw, err := privateFile(path, 4096)
		if err != nil {
			return env, errRelease
		}
		var candidate kubernetesRelease
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		var extra json.RawMessage
		if dec.Decode(&candidate) != nil || dec.Decode(&extra) != io.EOF {
			return env, errRelease
		}
		if candidate.Target != plan.Target || candidate.Version != plan.Version {
			continue
		}
		if env.release.Target != "" || !candidate.coordinates().Valid() || !validLabel.MatchString(candidate.Site) ||
			!cleanAbsolute(candidate.WriterProfile) || !kubernetes.ValidReleaseImage(candidate.Image) {
			return env, errRelease
		}
		env.release = candidate
	}
	if env.release.Target == "" {
		return env, errRelease
	}
	var err error
	env.reader, env.writer, err = loadKubernetesWriteScope(cfg, env.release.Site, env.release.Namespace, env.release.WriterProfile)
	return env, err
}

func loadKubernetesWriteScope(cfg collectorConfig, site, namespace, writerProfile string) (kubernetesSource, kubernetesSource, error) {
	var reader kubernetesSource
	for _, path := range cfg.KubernetesProfiles {
		source, err := loadKubernetesSource(path)
		if err != nil {
			return kubernetesSource{}, kubernetesSource{}, errRelease
		}
		if source.Site == site && slices.Contains(source.Namespaces, namespace) {
			if reader.Site != "" {
				return kubernetesSource{}, kubernetesSource{}, errRelease
			}
			reader = source
		}
	}
	writer, err := loadKubernetesSource(writerProfile)
	if err != nil || reader.Site == "" || writer.Site != reader.Site ||
		writer.Endpoint != reader.Endpoint || writer.CA != reader.CA ||
		writer.IdentityNamespace != reader.IdentityNamespace || writer.IdentityUID != reader.IdentityUID ||
		len(writer.Namespaces) != 1 || writer.Namespaces[0] != namespace {
		return kubernetesSource{}, kubernetesSource{}, errRelease
	}
	readerCredential, err := reader.WithResolvedBearerToken()
	if err != nil {
		return kubernetesSource{}, kubernetesSource{}, errRelease
	}
	writerCredential, err := writer.WithResolvedBearerToken()
	if err != nil || !readerCredential.IndependentBearerCredential(writerCredential) {
		return kubernetesSource{}, kubernetesSource{}, errRelease
	}
	return reader, writer, nil
}

func (env releaseEnvironment) plan(request OperationPlan, deploymentUID, baseline string) (OperationPlan, error) {
	raw, err := json.Marshal(struct {
		Cluster, Deployment, Site, Endpoint, CA, Namespace, Name, Container, Image string
	}{
		env.reader.IdentityUID, deploymentUID, env.reader.Site, env.reader.Endpoint, digest([]byte(env.reader.CA)),
		env.release.Namespace, env.release.Deployment, env.release.Container, env.release.Image,
	})
	if err != nil {
		return OperationPlan{}, err
	}
	request.SHA256 = ""
	request.ArtifactSHA256 = digest(raw)
	request.BaselineSHA256 = baseline
	bound, err := json.Marshal(struct {
		OperationPlan
		Reader, Writer kubernetes.ServiceAccountBinding
	}{request, *env.reader.ServiceAccount, *env.writer.ServiceAccount})
	if err != nil {
		return OperationPlan{}, err
	}
	request.SHA256 = digest(bound)
	return request, nil
}

func kubernetesReleaseOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, beforeWrite operationGate) (string, bool) {
	env, err := loadReleaseEnvironment(cfg, op.Plan)
	if err != nil {
		return "", false
	}
	reader, err := kubernetes.NewClient(env.reader.Config)
	if err != nil {
		return "", false
	}
	defer reader.CloseIdleConnections()
	target := env.release.coordinates()
	current, err := reader.ReadDeploymentRelease(ctx, target)
	if err != nil {
		return "", false
	}
	binding, err := env.plan(op.Plan, current.UID, op.Plan.BaselineSHA256)
	if err != nil || binding != op.Plan {
		return "", false
	}
	matches := func(state kubernetes.DeploymentReleaseState) bool {
		return state.UID == current.UID && state.Operation == op.ID && state.Image == env.release.Image && state.Ready
	}
	if matches(current) {
		return "running", false
	}
	if !execute || digest([]byte(current.Image)) != op.Plan.BaselineSHA256 {
		return "", false
	}
	writer, err := kubernetes.NewClient(env.writer.Config)
	if err != nil {
		return "", false
	}
	defer writer.CloseIdleConnections()
	apply, err := writer.PrepareDeploymentRelease(ctx, target, current.UID, current.Image, env.release.Image, op.ID)
	if err != nil {
		return "", false
	}
	if !beforeWrite.allowed(ctx) {
		return "", false
	}
	if err := apply(ctx); err != nil {
		if observed, readErr := reader.ReadDeploymentRelease(ctx, target); readErr == nil && matches(observed) {
			return "running", true
		}
		return "", true
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		observed, err := reader.ReadDeploymentRelease(ctx, target)
		if err == nil && matches(observed) {
			return "running", true
		}
		select {
		case <-ctx.Done():
			return "", true
		case <-ticker.C:
		}
	}
}
