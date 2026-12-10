package fleet

import (
	"context"
	"errors"
	"net/http"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
)

type ProgressReport struct {
	PlanSHA    string         `json:"plan_sha256"`
	ObservedAt time.Time      `json:"observed_at"`
	Nodes      []NodeProgress `json:"nodes"`
}

type NodeProgress struct {
	PXEUpdatedAt    *time.Time `json:"pxe_updated_at,omitempty"`
	BootUpdatedAt   *time.Time `json:"boot_updated_at,omitempty"`
	InstalledAt     *time.Time `json:"installed_at,omitempty"`
	Node            string     `json:"node"`
	Rack            string     `json:"rack,omitempty"`
	Role            string     `json:"role"`
	StageID         string     `json:"pxe_operation,omitempty"`
	BootID          string     `json:"boot_operation,omitempty"`
	DeploymentID    string     `json:"deployment,omitempty"`
	InstallState    string     `json:"install_state"`
	KubernetesState string     `json:"kubernetes_state"`
	NodeUID         string     `json:"node_uid,omitempty"`
}

func (s Station) Progress(ctx context.Context, cloud Cloud) (ProgressReport, error) {
	report := ProgressReport{PlanSHA: s.Plan.digest(), ObservedAt: time.Now().UTC(), Nodes: make([]NodeProgress, 0, len(s.Plan.Nodes))}
	var nodes map[string]ClusterNode
	for _, server := range s.Plan.Nodes[:3] {
		read, cancel := context.WithTimeout(ctx, 6*time.Second)
		live, err := s.clusterNodes(read, server, true)
		cancel()
		if err == nil {
			nodes = live
			break
		}
	}
	var faults error
	for _, expected := range s.Plan.Nodes {
		p := NodeProgress{Node: expected.Name, Role: expected.Role, Rack: expected.Rack,
			InstallState: "preinstalled", KubernetesState: "unknown"}
		if nodes != nil {
			current, exists := nodes[expected.Name]
			switch {
			case !exists:
				p.KubernetesState = "not_joined"
			case !current.matches(expected):
				p.KubernetesState = "identity_mismatch"
			case !current.Ready():
				p.KubernetesState = "not_ready"
			case current.Spec.Unschedulable:
				p.KubernetesState = "cordoned"
			default:
				p.KubernetesState = "ready"
			}
			if current.matches(expected) {
				p.NodeUID = current.Metadata.UID
			}
		}
		if expected.PXE != nil {
			if err := cloud.readInstallProgress(ctx, s.Plan, expected, &p); err != nil {
				faults = errors.Join(faults, err)
			}
		}
		report.Nodes = append(report.Nodes, p)
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
	}
	return report, faults
}

func (c Cloud) readInstallProgress(ctx context.Context, plan Plan, node Node, p *NodeProgress) error {
	stage, err := c.findOperation(ctx, plan, node, "stage-bare-metal-pxe")
	if err != nil {
		p.InstallState = "unknown"
		if missingOperation(err) {
			p.InstallState = "pending_pxe"
			return nil
		}
		return err
	}
	p.StageID, p.InstallState, p.PXEUpdatedAt = stage.ID, "pxe_"+stage.Status, stage.UpdatedAt
	if stage.Status != "succeeded" {
		return nil
	}
	boot, err := c.findOperation(ctx, plan, node, "power-on-bare-metal")
	if err != nil {
		if missingOperation(err) {
			return nil
		}
		return err
	}
	p.BootID, p.InstallState, p.BootUpdatedAt = boot.ID, "boot_"+boot.Status, boot.UpdatedAt
	if boot.BareMetalDeployment == nil || boot.BareMetalDeployment.Deployment == nil {
		return nil
	}
	deployment := boot.BareMetalDeployment.Deployment
	if deployment.SystemID != node.SystemID || deployment.ImageSHA256 != node.PXE.ImageSHA256 ||
		deployment.Installer != node.PXE.Installer || deployment.StageOperation != stage.ID || deployment.BootOperation != boot.ID {
		p.InstallState = "identity_mismatch"
		return errors.New("bare-metal deployment binding changed")
	}
	p.DeploymentID = deployment.ID
	p.InstallState, p.InstalledAt = deployment.State, deployment.RecordedAt
	return nil
}

func missingOperation(err error) bool {
	var status *projecthttp.StatusError
	return errors.As(err, &status) && status.Status == http.StatusNotFound
}
