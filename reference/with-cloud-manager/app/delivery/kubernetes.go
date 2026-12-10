package delivery

import (
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

var (
	resourceQuantity   = regexp.MustCompile(`^[1-9][0-9]{0,5}(Mi|Gi|Ti)$`)
	containerMount     = regexp.MustCompile(`^/data(/[a-zA-Z0-9_-]+){0,5}$`)
	snapshotUIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
)

const installOwner = "cloud-manager.plumego.io/application-install"

type KubernetesInstall struct {
	Application  Application         `json:"application"`
	Namespace    string              `json:"namespace"`
	Replicas     int                 `json:"replicas"`
	ConfigMap    string              `json:"config_map,omitempty"`
	Secret       string              `json:"secret,omitempty"`
	DatabaseHost string              `json:"database_host,omitempty"`
	Storage      *KubernetesVolume   `json:"storage,omitempty"`
	Ingress      *ApplicationIngress `json:"ingress,omitempty"`
}

type KubernetesVolume struct {
	StorageClass string                    `json:"storage_class"`
	Size         string                    `json:"size"`
	Mount        string                    `json:"mount"`
	Snapshot     *KubernetesVolumeSnapshot `json:"snapshot,omitempty"`
}

type KubernetesVolumeSnapshot struct {
	Name string `json:"name"`
	UID  string `json:"uid"`
}

type ApplicationIngress struct {
	Class  string `json:"class"`
	Host   string `json:"host"`
	Secret string `json:"tls_secret"`
}

type InstallManifest struct {
	Kind string
	JSON []byte
}

func (k KubernetesInstall) validate() error {
	if k.Application.Template == "lnmp" || k.Application.Validate() != nil || k.Application.Port < 1024 || !namePattern.MatchString(k.Namespace) ||
		k.Replicas < 1 || k.Replicas > 10 || !optionalKubeName(k.ConfigMap) || !optionalKubeName(k.Secret) {
		return errors.New("invalid Kubernetes application profile")
	}
	if k.Application.Database != nil && !namePattern.MatchString(k.DatabaseHost) ||
		k.Application.Database == nil && k.DatabaseHost != "" {
		return errors.New("database host must reference a service in the application namespace")
	}
	if k.Storage != nil && (k.Replicas != 1 || !namePattern.MatchString(k.Storage.StorageClass) ||
		!resourceQuantity.MatchString(k.Storage.Size) || !containerMount.MatchString(k.Storage.Mount)) {
		return errors.New("persistent applications require a single replica and a bounded PVC under /data")
	}
	if volume := k.Storage; volume != nil && volume.Snapshot != nil &&
		(!namePattern.MatchString(volume.Snapshot.Name) || !snapshotUIDPattern.MatchString(volume.Snapshot.UID)) {
		return errors.New("volume snapshot name and UID are required")
	}
	if k.Ingress != nil && (!namePattern.MatchString(k.Ingress.Class) || !validDomain(k.Ingress.Host) || !namePattern.MatchString(k.Ingress.Secret)) {
		return errors.New("invalid application ingress")
	}
	return nil
}

func optionalKubeName(value string) bool { return value == "" || namePattern.MatchString(value) }

func (k KubernetesInstall) Render(owner string) ([]InstallManifest, error) {
	if err := k.validate(); err != nil {
		return nil, err
	}
	if len(owner) != 64 || strings.Trim(owner, "abcdef0123456789") != "" {
		return nil, errors.New("invalid installation identity")
	}
	app := k.Application
	selector := map[string]string{"app.kubernetes.io/name": app.Name, "app.kubernetes.io/managed-by": "plumego-cloud-manager"}
	var manifests []InstallManifest
	add := func(apiVersion, kind string, spec map[string]any) error {
		object := map[string]any{"apiVersion": apiVersion, "kind": kind,
			"metadata": map[string]any{"name": app.Name, "namespace": k.Namespace, "labels": selector, "annotations": map[string]string{installOwner: owner}}, "spec": spec}
		raw, err := json.Marshal(object)
		if err == nil {
			manifests = append(manifests, InstallManifest{Kind: kind, JSON: raw})
		}
		return err
	}
	env := []map[string]string{}
	set := func(name, value string) { env = append(env, map[string]string{"name": name, "value": value}) }
	container := map[string]any{
		"name": "web", "image": app.Image, "ports": []any{map[string]any{"name": "http", "containerPort": app.Port}},
		"readinessProbe":  map[string]any{"httpGet": map[string]any{"path": app.HealthPath, "port": "http"}, "periodSeconds": 2},
		"securityContext": map[string]any{"allowPrivilegeEscalation": false, "capabilities": map[string]any{"drop": []string{"ALL"}}},
		"resources":       map[string]any{"requests": map[string]string{"cpu": "25m", "memory": "32Mi"}, "limits": map[string]string{"cpu": "1", "memory": "512Mi"}},
	}
	if app.Template == "static-site" {
		container["command"] = []string{"python", "-u", "-c", staticServer}
		set("SITE_TITLE", app.Title)
		set("SITE_PORT", strconv.Itoa(app.Port))
		set("PYTHONDONTWRITEBYTECODE", "1")
	}
	envFrom := []map[string]any{}
	if k.ConfigMap != "" {
		envFrom = append(envFrom, map[string]any{"configMapRef": map[string]string{"name": k.ConfigMap}})
	}
	if k.Secret != "" {
		envFrom = append(envFrom, map[string]any{"secretRef": map[string]string{"name": k.Secret}})
	}
	if len(envFrom) > 0 {
		container["envFrom"] = envFrom
	}
	mounts, volumes := []map[string]any{}, []map[string]any{}
	if app.Database != nil {
		set("DB_HOST", k.DatabaseHost)
		set("DB_PORT", "5432")
		set("DB_NAME", app.Database.Name)
		set("DB_USER", app.Database.User)
		set("DB_PASSWORD_FILE", credentialsDirectory+"/password")
		mounts = append(mounts, map[string]any{"name": "database-credentials", "mountPath": credentialsDirectory, "readOnly": true})
		volumes = append(volumes, map[string]any{"name": "database-credentials", "secret": map[string]any{"secretName": app.Database.Credentials,
			"items": []map[string]string{{"key": "password", "path": "password"}}}})
	}
	if k.Storage != nil {
		spec := map[string]any{"accessModes": []string{"ReadWriteOnce"},
			"storageClassName": k.Storage.StorageClass, "resources": map[string]any{"requests": map[string]string{"storage": k.Storage.Size}}}
		if snapshot := k.Storage.Snapshot; snapshot != nil {
			spec["dataSource"] = map[string]string{"apiGroup": "snapshot.storage.k8s.io", "kind": "VolumeSnapshot", "name": snapshot.Name}
			spec["volumeMode"] = "Filesystem"
		}
		if err := add("v1", "PersistentVolumeClaim", spec); err != nil {
			return nil, err
		}
		mounts = append(mounts, map[string]any{"name": "data", "mountPath": k.Storage.Mount})
		volumes = append(volumes, map[string]any{"name": "data", "persistentVolumeClaim": map[string]string{"claimName": app.Name}})
	}
	if len(mounts) > 0 {
		container["volumeMounts"] = mounts
	}
	if len(env) > 0 {
		container["env"] = env
	}
	pod := map[string]any{"automountServiceAccountToken": false, "containers": []any{container}, "securityContext": map[string]any{
		"runAsNonRoot": true, "runAsUser": 10001, "runAsGroup": 10001, "fsGroup": 10001, "seccompProfile": map[string]string{"type": "RuntimeDefault"}}}
	if len(volumes) > 0 {
		pod["volumes"] = volumes
	}
	spec := map[string]any{"replicas": k.Replicas, "selector": map[string]any{"matchLabels": selector},
		"template": map[string]any{"metadata": map[string]any{"labels": selector}, "spec": pod}}
	if k.Storage != nil {
		spec["strategy"] = map[string]string{"type": "Recreate"}
	}
	if err := add("apps/v1", "Deployment", spec); err != nil {
		return nil, err
	}
	if err := add("v1", "Service", map[string]any{"type": "ClusterIP", "selector": selector,
		"ports": []map[string]any{{"name": "http", "port": app.Port, "targetPort": "http", "protocol": "TCP"}}}); err != nil {
		return nil, err
	}
	if route := k.Ingress; route != nil {
		backend := map[string]any{"service": map[string]any{"name": app.Name, "port": map[string]string{"name": "http"}}}
		path := map[string]any{"path": "/", "pathType": "Prefix", "backend": backend}
		rules := []map[string]any{{"host": route.Host, "http": map[string]any{"paths": []any{path}}}}
		if err := add("networking.k8s.io/v1", "Ingress", map[string]any{"ingressClassName": route.Class, "rules": rules,
			"tls": []map[string]any{{"hosts": []string{route.Host}, "secretName": route.Secret}}}); err != nil {
			return nil, err
		}
	}
	return manifests, nil
}
