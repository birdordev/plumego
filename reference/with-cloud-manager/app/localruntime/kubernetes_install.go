package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/provider/kubernetes"
)

type kubernetesInstallProfile struct {
	Site          string                     `json:"site"`
	WriterProfile string                     `json:"writer_profile"`
	Install       delivery.KubernetesInstall `json:"install"`
}

type installSession struct {
	profile kubernetesInstallProfile
	reader  *kubernetes.Client
	writer  *kubernetes.Client
	plan    OperationPlan
	nsUID   string
	objects []kubernetes.ApplicationInstallObject
	restore *kubernetes.ApplicationRestoreBinding
}

var errKubernetesInstall = errors.New("cannot verify the Kubernetes application installation")

func PlanKubernetesInstall(ctx context.Context, collector, name, version string) (OperationPlan, error) {
	cfg, err := readCollectorConfig(collector)
	if err != nil {
		return OperationPlan{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	session, err := openInstallSession(ctx, cfg, name, version)
	if err != nil {
		return OperationPlan{}, err
	}
	defer session.close()
	_, _, err = session.inspect(ctx)
	if err != nil {
		return OperationPlan{}, errKubernetesInstall
	}
	return session.plan, nil
}

func openInstallSession(ctx context.Context, cfg collectorConfig, name, version string) (*installSession, error) {
	var profile kubernetesInstallProfile
	for _, path := range cfg.KubernetesInstalls {
		var candidate kubernetesInstallProfile
		if delivery.DecodeFile(path, &candidate) != nil {
			return nil, errKubernetesInstall
		}
		if candidate.Install.Application.Name != name || candidate.Install.Application.Version != version {
			continue
		}
		if profile.Site != "" || !validLabel.MatchString(candidate.Site) || !cleanAbsolute(candidate.WriterProfile) {
			return nil, errKubernetesInstall
		}
		profile = candidate
	}
	if profile.Site == "" {
		return nil, errKubernetesInstall
	}
	namespace := profile.Install.Namespace
	readerCfg, writerCfg, err := loadKubernetesWriteScope(cfg, profile.Site, namespace, profile.WriterProfile)
	if err != nil {
		return nil, errKubernetesInstall
	}
	reader, err := kubernetes.NewClient(readerCfg.Config)
	if err != nil {
		return nil, errKubernetesInstall
	}
	writer, err := kubernetes.NewClient(writerCfg.Config)
	if err != nil {
		reader.CloseIdleConnections()
		return nil, errKubernetesInstall
	}
	session := &installSession{profile: profile, reader: reader, writer: writer}
	if err := session.bind(ctx, readerCfg, writerCfg); err != nil {
		session.close()
		return nil, err
	}
	return session, nil
}

func (s *installSession) close() {
	s.reader.CloseIdleConnections()
	s.writer.CloseIdleConnections()
}

func (s *installSession) bind(ctx context.Context, reader, writer kubernetesSource) error {
	nsUID, err := s.reader.ReadApplicationNamespace(ctx, s.profile.Install.Namespace)
	if err != nil {
		return errKubernetesInstall
	}
	s.nsUID = nsUID
	s.restore, err = s.readRestoreBinding(ctx)
	if err != nil {
		return errKubernetesInstall
	}
	content, err := json.Marshal(struct {
		Install                                      delivery.KubernetesInstall
		Site, Endpoint, CA, ClusterUID, NamespaceUID string
		Restore                                      *kubernetes.ApplicationRestoreBinding `json:",omitempty"`
	}{s.profile.Install, reader.Site, reader.Endpoint, digest([]byte(reader.CA)), reader.IdentityUID, nsUID, s.restore})
	if err != nil {
		return errKubernetesInstall
	}
	artifact := digest(content)
	manifests, err := s.profile.Install.Render(artifact)
	if err != nil {
		return err
	}
	for _, doc := range manifests {
		s.objects = append(s.objects, kubernetes.ApplicationInstallObject{Kind: doc.Kind, Body: doc.JSON})
	}
	application := s.profile.Install.Application
	s.plan = OperationPlan{Kind: "kubernetes-install", Target: application.Name, Version: application.Version, Action: "install",
		ArtifactSHA256: artifact, BaselineSHA256: digest([]byte(nsUID))}
	bound, err := json.Marshal(struct {
		Plan           OperationPlan
		Objects        []kubernetes.ApplicationInstallObject
		Reader, Writer kubernetes.ServiceAccountBinding
	}{s.plan, s.objects, *reader.ServiceAccount, *writer.ServiceAccount})
	if err != nil {
		return errKubernetesInstall
	}
	s.plan.SHA256 = digest(bound)
	return nil
}

func (s *installSession) readRestoreBinding(ctx context.Context) (*kubernetes.ApplicationRestoreBinding, error) {
	storage := s.profile.Install.Storage
	if storage == nil || storage.Snapshot == nil {
		return nil, nil
	}
	binding, err := s.reader.ReadApplicationRestoreBinding(ctx, s.profile.Install.Namespace, kubernetes.ApplicationRestoreSource{
		Name: storage.Snapshot.Name, UID: storage.Snapshot.UID, StorageClass: storage.StorageClass, Size: storage.Size,
	})
	return &binding, err
}

func (s *installSession) inspect(ctx context.Context) ([]kubernetes.ApplicationInstallObject, bool, error) {
	uid, err := s.reader.ReadApplicationNamespace(ctx, s.profile.Install.Namespace)
	if err != nil || uid != s.nsUID {
		return nil, false, errKubernetesInstall
	}
	var missing []kubernetes.ApplicationInstallObject
	ready := true
	for _, object := range s.objects {
		state, err := s.reader.ReadApplicationInstallObject(ctx, s.profile.Install.Namespace, s.profile.Install.Application.Name, object)
		if err != nil {
			return nil, false, err
		}
		if !state.Exists {
			missing = append(missing, object)
		}
		ready = ready && state.Ready
	}
	return missing, ready, nil
}

func kubernetesInstallOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool, error) {
	s, err := openInstallSession(ctx, cfg, op.Plan.Target, op.Plan.Version)
	if err != nil {
		return "", false, operationError("install_preflight", err)
	}
	defer s.close()
	if s.plan != op.Plan {
		return "", false, operationError("install_plan", errKubernetesInstall)
	}
	missing, ready, err := s.inspect(ctx)
	if err != nil {
		return "", false, operationError("install_readback", err)
	}
	if ready {
		return "running", false, nil
	}
	if !execute {
		return "", false, nil
	}
	if len(missing) == 0 {
		return "", true, nil
	}
	ns, name := s.profile.Install.Namespace, s.profile.Install.Application.Name
	for _, object := range missing {
		if err := s.writer.CreateApplicationInstallObject(ctx, ns, s.nsUID, name, object, true); err != nil {
			return "", false, operationError("install_dry_run", err)
		}
	}
	dispatched := false
	var dispatchErr error
	for _, object := range missing {
		if gate == nil {
			return "", dispatched, operationError("install_authorization", errKubernetesInstall)
		}
		if err := gate(ctx); err != nil {
			return "", dispatched, operationError("install_authorization", err)
		}
		if s.restore != nil && object.Kind == "PersistentVolumeClaim" {
			source, err := s.readRestoreBinding(ctx)
			if err != nil || source == nil || *source != *s.restore {
				return "", dispatched, operationError("install_snapshot", errors.Join(errKubernetesInstall, err))
			}
		}
		if err := ctx.Err(); err != nil {
			return "", dispatched, operationError("install_dispatch", err)
		}
		dispatched = true
		if err := s.writer.CreateApplicationInstallObject(ctx, ns, s.nsUID, name, object, false); err != nil {
			dispatchErr = operationError("install_dispatch", err)
			break
		}
	}
	_, ready, err = s.inspect(ctx)
	if err == nil && ready {
		return "running", dispatched, dispatchErr
	}
	return "", dispatched, errors.Join(dispatchErr, operationError("install_readback", err))
}
