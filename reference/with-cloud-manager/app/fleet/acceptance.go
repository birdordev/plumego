package fleet

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Acceptance struct {
	Namespace      string `json:"namespace"`
	Client         string `json:"client"`
	Peer           string `json:"peer"`
	Container      string `json:"container"`
	Image          string `json:"image"`
	PeerPort       int    `json:"peer_port"`
	Service        string `json:"service"`
	ServicePort    int    `json:"service_port"`
	Ingress        string `json:"ingress"`
	IngressService string `json:"ingress_service"`
	IngressHost    string `json:"ingress_host"`
	IngressPort    int    `json:"ingress_port"`
	Claim          string `json:"claim"`
	ContentSHA     string `json:"content_sha256"`
}

var proofHostname = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,251}[a-z0-9]$`)

func (a Acceptance) valid() bool {
	for _, name := range []string{a.Namespace, a.Client, a.Peer, a.Container, a.Service, a.Ingress, a.IngressService, a.Claim} {
		if !labelPattern.MatchString(name) {
			return false
		}
	}
	for _, port := range []int{a.PeerPort, a.ServicePort, a.IngressPort} {
		if port < 1 || port > 65535 {
			return false
		}
	}
	return a.Client != a.Peer && proofHostname.MatchString(a.IngressHost) && imagePattern.MatchString(a.Image) && shaPattern.MatchString(a.ContentSHA)
}

type AcceptanceCheck struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

type AcceptanceReport struct {
	PlanSHA    string            `json:"plan_sha256"`
	ClusterUID string            `json:"cluster_uid,omitempty"`
	ObservedAt time.Time         `json:"observed_at"`
	Delivery   Delivery          `json:"delivery"`
	Checks     []AcceptanceCheck `json:"checks"`
}

type checkPod struct {
	Metadata struct {
		UID               string
		Labels            map[string]string
		DeletionTimestamp *time.Time
	}
	Spec struct {
		NodeName    string
		HostNetwork bool
		Volumes     []struct {
			Name                  string
			PersistentVolumeClaim *struct{ ClaimName string }
		}
		Containers []struct {
			Name         string
			Image        string
			VolumeMounts []struct {
				Name        string
				MountPath   string
				SubPath     string
				SubPathExpr string
			}
		}
	}
	Status struct {
		PodIP             string
		Phase             string
		ContainerStatuses []struct {
			Name    string
			Ready   bool
			ImageID string
		}
	}
}

const proofLabel = "cloud-manager.birdordev.com/fleet-proof"
const proofMount = "/fleet-proof"

func (s Station) CheckAcceptance(ctx context.Context) (AcceptanceReport, error) {
	report := AcceptanceReport{PlanSHA: s.Plan.digest(), ObservedAt: time.Now().UTC()}
	a := s.Plan.Acceptance
	if a == nil || !a.valid() {
		return report, errors.New("approved fleet acceptance settings required")
	}
	delivery, err := s.CheckDelivery(ctx)
	report.Delivery = delivery
	if err != nil {
		return report, err
	}
	server := s.Plan.Nodes[0]
	report.ClusterUID, err = s.kubeUIDAt(ctx, server, "namespace", "", "kube-system")
	if err != nil {
		return report, err
	}
	client, err := s.findProbe(ctx, server, a.Client)
	if err != nil {
		return report, err
	}
	peer, err := s.findProbe(ctx, server, a.Peer)
	if err != nil {
		return report, err
	}
	if client.Spec.NodeName == peer.Spec.NodeName || !deliveryContains(delivery, client.Spec.NodeName) ||
		!deliveryContains(delivery, peer.Spec.NodeName) {
		return report, errors.New("probe pods must run on distinct verified nodes")
	}
	podIP, err := netip.ParseAddr(peer.Status.PodIP)
	podCIDR, _ := netip.ParsePrefix(s.Plan.PodCIDR)
	if err != nil || !podCIDR.Contains(podIP) {
		return report, errors.New("peer probe IP outside approved pod network")
	}

	record := func(name string, err error) {
		state := "passed"
		if err != nil {
			state = "failed"
		}
		report.Checks = append(report.Checks, AcceptanceCheck{Name: name, State: state})
	}
	record("pinned_image_running", nil)
	dns := a.Service + "." + a.Namespace + ".svc"
	_, err = s.execProbe(ctx, server, a.Client, "nslookup", dns)
	record("service_dns", err)
	record("cross_node_pod", s.checkHTTPMarker(ctx, server, probeURL(podIP.String(), a.PeerPort)))
	record("cluster_service", s.checkHTTPMarker(ctx, server, probeURL(dns, a.ServicePort)))
	record("ingress_route", s.checkIngress(ctx, server))
	record("persistent_volume", s.checkPersistentMarker(ctx, server, client, peer))
	for name, initial := range map[string]checkPod{a.Client: client, a.Peer: peer} {
		pod, err := s.findProbe(ctx, server, name)
		if err != nil || pod.Metadata.UID != initial.Metadata.UID || pod.Spec.NodeName != initial.Spec.NodeName ||
			pod.Status.PodIP != initial.Status.PodIP || pod.Status.ContainerStatuses[0].ImageID != initial.Status.ContainerStatuses[0].ImageID {
			record("probe_identity_stable", errors.New("probe identity changed"))
			return report, errors.New("probe identity changed during acceptance")
		}
	}
	anchor, err := s.kubeUIDAt(ctx, server, "namespace", "", "kube-system")
	if err != nil || anchor != report.ClusterUID {
		return report, errors.New("cluster identity changed during acceptance")
	}
	record("probe_identity_stable", nil)
	for _, check := range report.Checks {
		if check.State != "passed" {
			return report, errors.New("fleet workload acceptance failed")
		}
	}
	return report, nil
}

func (s Station) findProbe(ctx context.Context, server Node, name string) (checkPod, error) {
	var pod checkPod
	a := s.Plan.Acceptance
	data, err := s.Kubernetes(ctx, server, nil, "-n", a.Namespace, "get", "pod", name, "-o", "json")
	if err != nil || json.Unmarshal(data, &pod) != nil || pod.Metadata.UID == "" ||
		pod.Metadata.Labels[proofLabel] != s.Plan.ID || pod.Metadata.DeletionTimestamp != nil || pod.Spec.HostNetwork ||
		pod.Status.Phase != "Running" || len(pod.Spec.Containers) != 1 || len(pod.Status.ContainerStatuses) != 1 {
		return pod, fmt.Errorf("missing or invalid acceptance pod %s", name)
	}
	spec, status := pod.Spec.Containers[0], pod.Status.ContainerStatuses[0]
	if spec.Name != a.Container || spec.Image != a.Image || status.Name != a.Container || status.ImageID == "" || !status.Ready {
		return pod, fmt.Errorf("acceptance pod image or readiness mismatch: %s", name)
	}
	return pod, nil
}

func (s Station) execProbe(ctx context.Context, server Node, pod string, args ...string) ([]byte, error) {
	a := s.Plan.Acceptance
	probe, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	return s.Kubernetes(probe, server, nil, append([]string{"-n", a.Namespace, "exec", pod, "-c", a.Container, "--"}, args...)...)
}

func (s Station) checkHTTPMarker(ctx context.Context, server Node, address string, headers ...string) error {
	args := append([]string{"wget", "-q", "-T", "5", "-O", "-"}, headers...)
	data, err := s.execProbe(ctx, server, s.Plan.Acceptance.Client, append(args, address)...)
	if err != nil || digest(data) != s.Plan.Acceptance.ContentSHA {
		return errors.New("acceptance HTTP marker mismatch")
	}
	return nil
}

func (s Station) checkIngress(ctx context.Context, server Node) error {
	a := s.Plan.Acceptance
	var ingress struct {
		Spec struct {
			Rules []struct {
				Host string
				HTTP struct {
					Paths []struct {
						Path    string
						Backend struct{ Service struct{ Name string } }
					}
				}
			}
		}
	}
	data, err := s.Kubernetes(ctx, server, nil, "-n", a.Namespace, "get", "ingress", a.Ingress, "-o", "json")
	if err != nil || json.Unmarshal(data, &ingress) != nil {
		return errors.New("cannot read approved ingress")
	}
	for _, rule := range ingress.Spec.Rules {
		if rule.Host != a.IngressHost {
			continue
		}
		for _, route := range rule.HTTP.Paths {
			if (route.Path == "/" || route.Path == "/ready") && route.Backend.Service.Name == a.Service {
				address := probeURL(a.IngressService+"."+a.Namespace+".svc", a.IngressPort)
				return s.checkHTTPMarker(ctx, server, address, "--header=Host: "+a.IngressHost)
			}
		}
	}
	return errors.New("configured ingress route does not target the accepted service")
}

func (s Station) checkPersistentMarker(ctx context.Context, server Node, client, peer checkPod) error {
	a := s.Plan.Acceptance
	if !probeMountsClaim(client, a.Claim) || !probeMountsClaim(peer, a.Claim) {
		return errors.New("acceptance probe mount does not match approved claim")
	}
	data, err := s.Kubernetes(ctx, server, nil, "-n", a.Namespace, "get", "pvc", a.Claim, "-o", "jsonpath={.status.phase}")
	if err != nil || strings.TrimSpace(string(data)) != "Bound" {
		return errors.New("acceptance claim is not bound")
	}
	for _, pod := range []string{a.Client, a.Peer} {
		data, err := s.execProbe(ctx, server, pod, "sha256sum", proofMount+"/ready")
		fields := strings.Fields(string(data))
		if err != nil || len(fields) != 2 || fields[0] != a.ContentSHA || fields[1] != proofMount+"/ready" {
			return errors.New("persistent marker could not be read")
		}
	}
	probe := rand.Text()
	path := proofMount + "/accept-" + probe
	_, writeErr := s.execProbe(ctx, server, a.Peer, "sh", "-c",
		`umask 077; set -C; printf '%s' "$1" > "$2"`, "fleet-probe", probe, path)
	var readback []byte
	var readErr error
	if writeErr == nil {
		readback, readErr = s.execProbe(ctx, server, a.Client, "cat", path)
	}
	_, cleanupErr := s.execProbe(context.WithoutCancel(ctx), server, a.Peer, "sh", "-c",
		`if [ -f "$2" ] && [ "$(cat "$2")" = "$1" ]; then rm -- "$2"; fi`, "fleet-probe", probe, path)
	if writeErr != nil || readErr != nil || string(readback) != probe || cleanupErr != nil {
		return errors.New("cross-node PVC write, read or cleanup failed")
	}
	return nil
}

func probeMountsClaim(pod checkPod, claim string) bool {
	for _, mount := range pod.Spec.Containers[0].VolumeMounts {
		if mount.MountPath != proofMount || mount.SubPath != "" || mount.SubPathExpr != "" {
			continue
		}
		for _, volume := range pod.Spec.Volumes {
			if volume.Name == mount.Name && volume.PersistentVolumeClaim != nil && volume.PersistentVolumeClaim.ClaimName == claim {
				return true
			}
		}
	}
	return false
}

func deliveryContains(report Delivery, name string) bool {
	for _, node := range report.Nodes {
		if node.Name == name && node.State == "ready" {
			return true
		}
	}
	return false
}

func probeURL(host string, port int) string {
	return "http://" + host + ":" + strconv.Itoa(port) + "/ready"
}

func (s Station) maintenanceWorkloads(ctx context.Context, server Node, target string) error {
	a := s.Plan.Acceptance
	if a == nil {
		return nil
	}
	client, err := s.findProbe(ctx, server, a.Client)
	if err != nil {
		return err
	}
	if client.Spec.NodeName == target {
		return errors.New("business probe must run outside the maintenance target")
	}
	if err := s.checkHTTPMarker(ctx, server, probeURL(a.Service+"."+a.Namespace+".svc", a.ServicePort)); err != nil {
		return err
	}
	return s.checkIngress(ctx, server)
}
