package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/podmonitor"
)

var imagePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]{0,220}@sha256:[a-f0-9]{64}$`)

type Enrollment struct {
	Namespace  string   `json:"namespace"`
	Connector  string   `json:"connector"`
	Principal  string   `json:"principal"`
	Image      string   `json:"image"`
	Namespaces []string `json:"workload_namespaces"`
	Logs       bool     `json:"logs"`
}

func (e Enrollment) Validate() error {
	if !labelPattern.MatchString(e.Namespace) || !labelPattern.MatchString(e.Connector) ||
		!models.ValidRequestSegment(e.Principal) || !imagePattern.MatchString(e.Image) ||
		len(e.Namespaces) < 1 || len(e.Namespaces) > 16 {
		return errors.New("invalid fleet enrollment")
	}
	seen := map[string]bool{}
	for _, name := range e.Namespaces {
		if !labelPattern.MatchString(name) || strings.HasPrefix(name, "kube-") || name == e.Namespace || seen[name] {
			return errors.New("invalid or duplicate workload namespace")
		}
		seen[name] = true
	}
	if e.Namespace == "default" || strings.HasPrefix(e.Namespace, "kube-") {
		return errors.New("dedicated connector namespace required")
	}
	return nil
}

type EnrollmentResult struct {
	Anchor    string `json:"anchor"`
	Connector string `json:"connector"`
	State     string `json:"state"`
}

func (s Station) Enroll(ctx context.Context, cloud Cloud, e Enrollment, apiURL, tokenPath string) (EnrollmentResult, error) {
	if err := e.Validate(); err != nil {
		return EnrollmentResult{}, err
	}
	if _, err := s.CheckDelivery(ctx); err != nil {
		return EnrollmentResult{}, err
	}
	tokenData, err := privateFile(tokenPath, 4096)
	token := strings.TrimSpace(string(tokenData))
	if err != nil || !projecthttp.ValidToken(token) || token == cloud.token {
		return EnrollmentResult{}, errors.New("dedicated enrollment token file required")
	}
	connectorCloud, err := NewCloud(s.Plan, apiURL, token, cloud.transport)
	if err != nil || connectorCloud.project.Scheme != "https" || connectorCloud.project.String() != cloud.project.String() {
		return EnrollmentResult{}, errors.New("invalid connector control endpoint")
	}
	seed := s.Plan.Nodes[0]
	for _, ns := range e.Namespaces {
		if _, err := s.kubeUID(ctx, "namespace", "", ns); err != nil {
			return EnrollmentResult{}, fmt.Errorf("workload namespace not available: %s", ns)
		}
	}
	if err := s.applyObjects(ctx, e.identityObjects()); err != nil {
		return EnrollmentResult{}, err
	}
	anchor, err := s.kubeUID(ctx, "namespace", "", e.Namespace)
	if err != nil {
		return EnrollmentResult{}, err
	}
	serviceAccount, err := s.kubeUID(ctx, "serviceaccount", e.Namespace, "reader")
	if err != nil {
		return EnrollmentResult{}, err
	}
	result := EnrollmentResult{Anchor: anchor, Connector: e.Connector, State: "registering"}
	if err := cloud.enrollConnector(ctx, connectorCloud, s.Plan, e, anchor); err != nil {
		return result, err
	}

	ca, err := s.Remote.Run(ctx, seed, readServerCA, []string{seed.SystemID}, nil)
	if cert, _ := pem.Decode(ca); err != nil || cert == nil || cert.Type != "CERTIFICATE" {
		return result, errors.New("unable to read server CA")
	}
	data, err := s.Kubernetes(ctx, seed, nil, "get", "service", "kubernetes", "-n", "default", "-o", "json")
	var service struct{ Spec struct{ ClusterIP string } }
	if err != nil || json.Unmarshal(data, &service) != nil {
		return result, errors.New("unable to read Kubernetes service address")
	}
	ip, err := netip.ParseAddr(service.Spec.ClusterIP)
	cidr, _ := netip.ParsePrefix(s.Plan.ServiceCIDR)
	if err != nil || !ip.Is4() || !cidr.Contains(ip) {
		return result, errors.New("Kubernetes service address outside approved network")
	}
	if err := s.applyObjects(ctx, e.connectorObjects(s.Plan, apiURL, token, anchor, serviceAccount, string(ca), ip)); err != nil {
		return result, err
	}
	result.State = "waiting_for_observation"
	if err := cloud.verifyConnector(ctx, e, anchor); err != nil {
		return result, err
	}
	result.State = "online"
	return result, nil
}

const readServerCA = `set -eu
test "$(tr A-F a-f </sys/class/dmi/id/product_uuid)" = "$1"
exec cat /var/lib/rancher/k3s/server/tls/server-ca.crt
`

func (s Station) kubeUID(ctx context.Context, kind, ns, name string) (string, error) {
	return s.kubeUIDAt(ctx, s.Plan.Nodes[0], kind, ns, name)
}

func (s Station) kubeUIDAt(ctx context.Context, server Node, kind, ns, name string) (string, error) {
	args := []string{"get", kind, name, "-o", "jsonpath={.metadata.uid}"}
	if ns != "" {
		args = append(args, "-n", ns)
	}
	uid, err := s.Kubernetes(ctx, server, nil, args...)
	if err != nil || !labelPattern.Match(uid) {
		return "", errors.New("cannot establish Kubernetes object identity")
	}
	return string(uid), nil
}

type kubeObject map[string]any

func object(api, kind, ns, name string) kubeObject {
	meta := map[string]any{"name": name, "labels": map[string]string{"app.kubernetes.io/managed-by": "k3s-fleet"}}
	if ns != "" {
		meta["namespace"] = ns
	}
	return kubeObject{"apiVersion": api, "kind": kind, "metadata": meta}
}

func roleRule(group string, resources, verbs []string) map[string]any {
	return map[string]any{"apiGroups": []string{group}, "resources": resources, "verbs": verbs}
}

func (e Enrollment) identityObjects() []kubeObject {
	const rbac = "rbac.authorization.k8s.io/v1"
	policy := object("v1", "ConfigMap", e.Namespace, "connector-policy")
	approved, _ := json.Marshal(struct {
		Connector, Principal string
		Namespaces           []string
		Logs                 bool
	}{e.Connector, e.Principal, e.Namespaces, e.Logs})
	policy["data"] = map[string]string{"scope": digest(approved)}
	policy["immutable"] = true
	list := []kubeObject{object("v1", "Namespace", "", e.Namespace), policy, object("v1", "ServiceAccount", e.Namespace, "reader")}
	subjects := []map[string]string{{"kind": "ServiceAccount", "name": "reader", "namespace": e.Namespace}}
	bind := func(kind, ns, name, role string) kubeObject {
		o := object(rbac, kind, ns, name)
		o["roleRef"] = map[string]string{"apiGroup": "rbac.authorization.k8s.io", "kind": role, "name": name}
		o["subjects"] = subjects
		return o
	}
	name := "k3s-fleet-" + digest([]byte(e.Namespace))[:20]
	role := object(rbac, "ClusterRole", "", name)
	anchorRule := roleRule("", []string{"namespaces"}, []string{"get"})
	anchorRule["resourceNames"] = []string{e.Namespace}
	role["rules"] = []map[string]any{
		anchorRule,
		{"nonResourceURLs": []string{"/version"}, "verbs": []string{"get"}},
		roleRule("", []string{"nodes"}, []string{"list"}),
		roleRule("metrics.k8s.io", []string{"nodes"}, []string{"list"}),
		roleRule("authentication.k8s.io", []string{"selfsubjectreviews"}, []string{"create"}),
	}
	list = append(list, role, bind("ClusterRoleBinding", "", name, "ClusterRole"))
	for _, ns := range e.Namespaces {
		r := object(rbac, "Role", ns, name)
		rules := []map[string]any{
			roleRule("apps", []string{"deployments", "statefulsets", "daemonsets"}, []string{"list", "watch"}),
			roleRule("batch", []string{"jobs", "cronjobs"}, []string{"list", "watch"}),
			roleRule("", []string{"pods"}, []string{"get", "list", "watch"}),
			roleRule("", []string{"events"}, []string{"list"}),
			roleRule("events.k8s.io", []string{"events"}, []string{"list"}),
			roleRule("metrics.k8s.io", []string{"pods"}, []string{"list"}),
		}
		if e.Logs {
			rules = append(rules, roleRule("", []string{"pods/log"}, []string{"get"}))
		}
		r["rules"] = rules
		list = append(list, r, bind("RoleBinding", ns, name, "Role"))
	}
	return list
}

func (e Enrollment) connectorObjects(p Plan, apiURL, token, anchor, sa, ca string, ip netip.Addr) []kubeObject {
	const directory = "/run/cloud-manager"
	const kubeToken = "/run/cloud-manager-kube/token"
	profile, _ := json.Marshal(map[string]any{
		"site": p.Site, "endpoint": "https://" + ip.String() + ":443", "ca_pem": ca,
		"allowed_endpoint_cidrs": []string{netip.PrefixFrom(ip, 32).String()},
		"bearer_token_file":      kubeToken, "identity_namespace": e.Namespace, "identity_uid": anchor,
		"namespaces": e.Namespaces, "service_account": map[string]string{"namespace": e.Namespace, "name": "reader", "uid": sa},
		"pod_monitor": true, "pod_metrics": true, "node_metrics": true, "pod_events": true, "pod_logs": e.Logs,
	})
	config, _ := json.Marshal(map[string]any{
		"token_file": directory + "/token", "kubernetes_profiles": []string{directory + "/kubernetes.json"},
	})
	settings := object("v1", "ConfigMap", e.Namespace, "connector-config")
	settings["data"] = map[string]string{"kubernetes.json": string(profile), "connector.json": string(config)}
	secret := object("v1", "Secret", e.Namespace, "connector-token")
	secret["data"] = map[string][]byte{"token": []byte(token)}
	deployment := object("apps/v1", "Deployment", e.Namespace, "connector")
	labels := map[string]string{"app": "cloud-manager-connector"}
	deployment["spec"] = map[string]any{
		"replicas": 1, "selector": map[string]any{"matchLabels": labels}, "strategy": map[string]string{"type": "Recreate"},
		"template": map[string]any{
			"metadata": map[string]any{"labels": labels, "annotations": map[string]string{"cloud-manager/config-sha256": digest(profile)}},
			"spec": map[string]any{
				"serviceAccountName": "reader", "automountServiceAccountToken": false, "enableServiceLinks": false,
				"securityContext": map[string]any{"seccompProfile": map[string]string{"type": "RuntimeDefault"}},
				"containers": []map[string]any{{
					"name": "connector", "image": e.Image, "args": []string{"local-connectors", "watch", p.Tenant, p.Project, e.Connector, directory + "/connector.json"},
					"env": []map[string]string{{"name": "CLOUD_MANAGER_API_URL", "value": apiURL}},
					"securityContext": map[string]any{
						"runAsUser": 0, "runAsGroup": 0, "allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true,
						"capabilities": map[string][]string{"drop": {"ALL"}},
					},
					"resources": map[string]any{"requests": map[string]string{"cpu": "50m", "memory": "64Mi"},
						"limits": map[string]string{"memory": "256Mi"}},
					"volumeMounts": []map[string]any{
						{"name": "settings", "mountPath": directory, "readOnly": true},
						{"name": "identity", "mountPath": "/run/cloud-manager-kube", "readOnly": true},
					},
				}},
				"volumes": []map[string]any{{
					"name": "settings", "projected": map[string]any{"defaultMode": 0400, "sources": []map[string]any{
						{"configMap": map[string]string{"name": "connector-config"}},
						{"secret": map[string]string{"name": "connector-token"}},
					}},
				}, {
					"name": "identity", "projected": map[string]any{"defaultMode": 0400, "sources": []map[string]any{
						{"serviceAccountToken": map[string]any{"path": "token", "expirationSeconds": 3600}},
					}},
				}},
			},
		},
	}
	return []kubeObject{settings, secret, deployment}
}

func (s Station) applyObjects(ctx context.Context, items []kubeObject) error {
	body, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": items})
	if err != nil {
		return err
	}
	_, err = s.Kubernetes(ctx, s.Plan.Nodes[0], bytes.NewReader(body), "apply", "--server-side", "--field-manager=k3s-fleet", "-f", "-")
	return err
}

func (c Cloud) enrollConnector(ctx context.Context, agent Cloud, p Plan, e Enrollment, anchor string) error {
	base := c.project.JoinPath("local-connectors")
	target := base.JoinPath(e.Connector)
	var connector localruntime.Connector
	err := c.request(ctx, projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK}, nil, &connector)
	var status *projecthttp.StatusError
	if errors.As(err, &status) && status.Status == http.StatusNotFound {
		err = c.request(ctx, projecthttp.Request{Target: base, Method: http.MethodPost, Status: http.StatusCreated},
			localruntime.Registration{ID: e.Connector, Agent: e.Principal}, &connector)
	}
	if err != nil {
		return err
	}
	if connector.ID != e.Connector || connector.Agent != e.Principal || connector.Status == "revoked" {
		return errors.New("connector already bound to another or revoked identity")
	}
	if err := agent.request(ctx, projecthttp.Request{Target: target.JoinPath("observation"), Method: http.MethodGet, Status: http.StatusOK}, nil, &connector); err != nil {
		return fmt.Errorf("connector token binding: %w", err)
	}
	for _, ns := range e.Namespaces {
		input := podmonitor.Scope{Cluster: anchor, Namespace: ns, Site: p.Site, Connector: e.Connector}
		var scope podmonitor.Scope
		if err := c.request(ctx, projecthttp.Request{Target: c.project.JoinPath("pod-monitor", "scopes"), Method: http.MethodPost, Status: http.StatusCreated}, input, &scope); err != nil {
			return err
		}
		if scope.Cluster != anchor || scope.Namespace != ns || scope.Connector != e.Connector || scope.Site != p.Site {
			return errors.New("monitoring scope binding mismatch")
		}
	}
	return nil
}

func (c Cloud) verifyConnector(ctx context.Context, e Enrollment, anchor string) error {
	var connector localruntime.Snapshot
	if err := c.request(ctx, projecthttp.Request{
		Target: c.project.JoinPath("local-connectors", e.Connector), Method: http.MethodGet, Status: http.StatusOK,
	}, nil, &connector); err != nil {
		return err
	}
	if connector.Status != "online" || connector.ObservedAt == nil ||
		!slices.ContainsFunc(connector.Resources, func(v localruntime.Resource) bool { return v.ID == "kube:"+digest([]byte(anchor)) }) {
		return errors.New("waiting for first complete connector observation")
	}
	return nil
}
