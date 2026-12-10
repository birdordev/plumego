package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"

	"with-cloud-manager/internal/provider"
)

type ApplicationInstallObject struct {
	Kind string
	Body []byte
}

type ApplicationInstallState struct {
	Exists bool
	Ready  bool
}

func (c *Client) ReadApplicationNamespace(ctx context.Context, namespace string) (string, error) {
	if err := c.applicationScope(ctx, namespace); err != nil {
		return "", err
	}
	var current struct {
		typeMeta
		Metadata struct {
			objectMeta
			DeletionTimestamp *string `json:"deletionTimestamp"`
		} `json:"metadata"`
		Status struct {
			Phase string `json:"phase"`
		} `json:"status"`
	}
	if err := c.get(ctx, "/api/v1/namespaces/"+namespace, nil, 128<<10, nil, &current); err != nil {
		return "", err
	}
	if current.Version != "v1" || current.Kind != "Namespace" || current.Metadata.Name != namespace ||
		!provider.ValidWorkloadUID(current.Metadata.UID) || current.Metadata.DeletionTimestamp != nil || current.Status.Phase != "Active" {
		return "", &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return current.Metadata.UID, nil
}

func (c *Client) applicationScope(ctx context.Context, namespace string) error {
	if !provider.ValidWorkloadNamespace(namespace) || !slices.Contains(c.config.Namespaces, namespace) {
		return &provider.Failure{Kind: provider.Unauthorized}
	}
	return c.checkIdentity(ctx)
}

func (c *Client) ReadApplicationInstallObject(ctx context.Context, namespace, name string, object ApplicationInstallObject) (ApplicationInstallState, error) {
	if !provider.ValidWorkloadNamespace(name) {
		return ApplicationInstallState{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if err := c.applicationScope(ctx, namespace); err != nil {
		return ApplicationInstallState{}, err
	}
	path, version := applicationInstallPath(namespace, object.Kind)
	var desired, current map[string]any
	if path == "" || !validInstallObject(object, version, namespace, name, &desired) {
		return ApplicationInstallState{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if err := c.get(ctx, path+"/"+name, nil, maxPageBytes, nil, &current); err != nil {
		var failure *provider.Failure
		if errors.As(err, &failure) && failure.Kind == provider.Absent {
			return ApplicationInstallState{}, nil
		}
		return ApplicationInstallState{}, err
	}
	metadata, _ := current["metadata"].(map[string]any)
	uid, _ := metadata["uid"].(string)
	install, _ := metadata["annotations"].(map[string]any)
	if !provider.ValidWorkloadUID(uid) || metadata["deletionTimestamp"] != nil ||
		install["cloud-manager.plumego.io/application-install"] == nil || !installShape(current, desired) {
		return ApplicationInstallState{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return applicationObjectReadiness(object.Kind, current)
}

func applicationObjectReadiness(kind string, object map[string]any) (ApplicationInstallState, error) {
	state := ApplicationInstallState{Exists: true, Ready: true}
	status, _ := object["status"].(map[string]any)
	switch kind {
	case "Deployment":
		var deployment workloadObject
		raw, err := json.Marshal(object)
		if err != nil || json.Unmarshal(raw, &deployment) != nil {
			return ApplicationInstallState{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		state.Ready = deployment.deploymentRolloutState() == provider.WorkloadRolloutComplete
	case "PersistentVolumeClaim":
		state.Ready = status["phase"] == "Bound"
	}
	return state, nil
}

func (c *Client) CreateApplicationInstallObject(ctx context.Context, namespace, namespaceUID, name string, object ApplicationInstallObject, dryRun bool) error {
	path, version := applicationInstallPath(namespace, object.Kind)
	var desired map[string]any
	if !provider.ValidWorkloadNamespace(name) || path == "" || !validInstallObject(object, version, namespace, name, &desired) {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	uid, err := c.ReadApplicationNamespace(ctx, namespace)
	if err != nil {
		return err
	}
	if uid != namespaceUID {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	query := url.Values{"fieldValidation": {"Strict"}}
	if dryRun {
		query.Set("dryRun", "All")
	}
	res, err := c.sendKubernetesJSON(ctx, http.MethodPost, path, query, object.Body, "application/json", http.StatusCreated)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	var current map[string]any
	if err := decodeKubernetesJSON(res.Body, maxPageBytes, &current); err != nil {
		return err
	}
	if !installShape(current, desired) {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return nil
}

func validInstallObject(object ApplicationInstallObject, version, namespace, name string, desired *map[string]any) bool {
	if len(object.Body) > 32<<10 || json.Unmarshal(object.Body, desired) != nil {
		return false
	}
	meta, _ := (*desired)["metadata"].(map[string]any)
	annotations, _ := meta["annotations"].(map[string]any)
	spec, _ := (*desired)["spec"].(map[string]any)
	owner, _ := annotations["cloud-manager.plumego.io/application-install"].(string)
	return (*desired)["apiVersion"] == version && (*desired)["kind"] == object.Kind &&
		meta["namespace"] == namespace && meta["name"] == name && len(owner) == 64 && len(spec) != 0
}

func applicationInstallPath(ns, kind string) (string, string) {
	switch kind {
	case "Deployment":
		return "/apis/apps/v1/namespaces/" + ns + "/deployments", "apps/v1"
	case "PersistentVolumeClaim":
		return "/api/v1/namespaces/" + ns + "/persistentvolumeclaims", "v1"
	case "Service":
		return "/api/v1/namespaces/" + ns + "/services", "v1"
	case "Ingress":
		return "/apis/networking.k8s.io/v1/namespaces/" + ns + "/ingresses", "networking.k8s.io/v1"
	default:
		return "", ""
	}
}

// installShape compares explicitly managed values while allowing defaults added by the API.
func installShape(actual, desired any) bool {
	switch want := desired.(type) {
	case map[string]any:
		have, ok := actual.(map[string]any)
		if !ok {
			return false
		}
		for key, expected := range want {
			if key == "storage" {
				if a, aok := have[key].(string); aok {
					if e, eok := expected.(string); eok && a != e {
						if provider.KubernetesQuantityUnits(a, 1) == provider.KubernetesQuantityUnits(e, 1) {
							continue
						}
					}
				}
			}
			if key == "selector" {
				if selector, ok := expected.(map[string]any); ok {
					actual, _ := have[key].(map[string]any)
					if !maps.EqualFunc(actual, selector, reflect.DeepEqual) {
						return false
					}
				}
			}
			if !installShape(have[key], expected) {
				return false
			}
		}
		return true
	case []any:
		have, ok := actual.([]any)
		return ok && slices.EqualFunc(have, want, installShape)
	default:
		return reflect.DeepEqual(actual, desired)
	}
}
