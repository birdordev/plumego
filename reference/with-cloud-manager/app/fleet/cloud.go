package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
)

type Cloud struct {
	project   *url.URL
	token     string
	transport http.RoundTripper
}

func NewCloud(plan Plan, address, token string, transport http.RoundTripper) (Cloud, error) {
	base, err := projecthttp.BaseURL(address)
	if err != nil || !projecthttp.ValidToken(token) {
		return Cloud{}, errors.New("valid cloud-manager HTTPS endpoint and project token required")
	}
	return Cloud{
		project: base.JoinPath("v1", "tenants", plan.Tenant, "projects", plan.Project),
		token:   token, transport: transport,
	}, nil
}

func (c Cloud) request(ctx context.Context, plan projecthttp.Request, input, output any) error {
	var body []byte
	if input != nil {
		var err error
		body, err = json.Marshal(input)
		if err != nil {
			return err
		}
	}
	plan.Body = body
	var response bytes.Buffer
	if err := projecthttp.Run(ctx, plan, c.token, nil, &response, c.transport); err != nil {
		return err
	}
	if err := json.Unmarshal(response.Bytes(), output); err != nil {
		return errors.New("invalid project response")
	}
	return nil
}

type PreflightResult struct {
	Node       string    `json:"node"`
	BMCState   string    `json:"bmc_state,omitempty"`
	ObservedAt time.Time `json:"observed_at,omitempty"`
	Issue      string    `json:"issue,omitempty"`
}

func (c Cloud) Preflight(ctx context.Context, plan Plan, nodes []Node, now time.Time) ([]PreflightResult, error) {
	byAccount := make(map[string]map[string]inventory.Asset)
	for _, n := range nodes {
		if _, ok := byAccount[n.Account]; ok {
			continue
		}
		assets, err := c.bareMetal(ctx, n.Account, plan.Site)
		if err != nil {
			return nil, fmt.Errorf("bare-metal inventory %s: %w", n.Account, err)
		}
		byAccount[n.Account] = assets
	}
	results := make([]PreflightResult, 0, len(nodes))
	var blocked bool
	for _, n := range nodes {
		a, ok := byAccount[n.Account][n.SystemID]
		report := PreflightResult{Node: n.Name, BMCState: a.Status, ObservedAt: a.ObservedAt}
		switch {
		case !ok || a.OwnershipRevision != n.OwnershipRevision || a.Project != plan.Project:
			report.Issue = "ownership_or_identity_changed"
		case a.State != "observed" || a.ObservedAt.Before(now.Add(-15*time.Minute)) ||
			a.ObservedAt.After(now.Add(time.Minute)):
			report.Issue = "inventory_stale"
		case a.BareMetal == nil || a.BareMetal.Health != "ok":
			report.Issue = "hardware_health_unconfirmed"
		case n.PXE != nil && a.Status != "off":
			report.Issue = "pxe_requires_off"
		}
		blocked = blocked || report.Issue != ""
		results = append(results, report)
	}
	if blocked {
		return results, errors.New("fleet hardware preflight blocked")
	}
	return results, nil
}

func (c Cloud) bareMetal(ctx context.Context, account, site string) (map[string]inventory.Asset, error) {
	target := c.project.JoinPath("assets")
	query := url.Values{"kind": {"bare-metal"}, "account": {account}, "region": {site}, "limit": {"100"}}
	items := map[string]inventory.Asset{}
	for range 10 {
		target.RawQuery = query.Encode()
		var page inventory.Assets
		if err := c.request(ctx, projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK}, nil, &page); err != nil {
			return nil, err
		}
		for _, asset := range page.Items {
			if asset.Account != account || asset.Region != site || asset.Kind != "bare-metal" ||
				asset.Provider != "redfish" || items[asset.ID].ID != "" {
				return nil, errors.New("inconsistent Redfish inventory")
			}
			items[asset.ID] = asset
		}
		if page.Next == "" {
			return items, nil
		}
		if page.Next == query.Get("cursor") {
			break
		}
		query.Set("cursor", page.Next)
	}
	return nil, errors.New("bare-metal inventory exceeds pagination bounds")
}

type PXEProgress struct {
	Node         string `json:"node"`
	StageID      string `json:"stage_operation,omitempty"`
	BootID       string `json:"boot_operation,omitempty"`
	DeploymentID string `json:"deployment,omitempty"`
	State        string `json:"state"`
}

func (c Cloud) AdvancePXE(ctx context.Context, plan Plan, node Node) (PXEProgress, error) {
	progress := PXEProgress{Node: node.Name}
	if node.PXE == nil {
		return progress, errors.New("node has no approved PXE target")
	}
	stage, err := c.bareMetalOperation(ctx, plan, node, "pxe", "stage-bare-metal-pxe", nil)
	if err != nil {
		return progress, err
	}
	progress.StageID, progress.State = stage.ID, stage.Status
	if stage.Status != "succeeded" {
		return progress, operationProgress(stage.Status)
	}
	spec := &operations.BareMetalBootDeployment{StageOperation: stage.ID, ImageSHA256: node.PXE.ImageSHA256, Installer: node.PXE.Installer}
	boot, err := c.bareMetalOperation(ctx, plan, node, "power", "power-on-bare-metal", spec)
	if err != nil {
		return progress, err
	}
	progress.BootID, progress.State = boot.ID, boot.Status
	if boot.BareMetalDeployment == nil || boot.BareMetalDeployment.Deployment == nil {
		return progress, errors.New("boot operation has no registered deployment")
	}
	deployment := boot.BareMetalDeployment.Deployment
	input := operations.BareMetalDeploymentInput{
		StageOperation: stage.ID, BootOperation: boot.ID, ImageSHA256: node.PXE.ImageSHA256, Installer: node.PXE.Installer,
	}
	if deployment.BareMetalDeploymentInput != input || deployment.SystemID != node.SystemID ||
		deployment.Site != plan.Site || deployment.Account != node.Account || deployment.ID == "" {
		return progress, errors.New("mismatched deployment binding")
	}
	progress.DeploymentID, progress.State = deployment.ID, deployment.State
	switch deployment.State {
	case "pending":
		return progress, operationProgress(boot.Status)
	case "installed":
		if boot.Status == "succeeded" && shaPattern.MatchString(deployment.EvidenceSHA256) && deployment.RecordedAt != nil {
			return progress, nil
		}
	}
	return progress, errors.New("installation requires review")
}

func (c Cloud) bareMetalOperation(ctx context.Context, plan Plan, node Node, route, action string, spec *operations.BareMetalBootDeployment) (operations.Operation, error) {
	var op operations.Operation
	key := plan.operationKey(node, action)
	err := c.request(ctx, projecthttp.Request{
		Target: c.project.JoinPath("bare-metal", route), Method: http.MethodPost, Status: http.StatusAccepted,
		Key: key, Match: strconv.Quote(strconv.FormatInt(node.OwnershipRevision, 10)),
	}, operations.BareMetalChangeInput{Account: node.Account, Site: plan.Site, AssetID: node.SystemID, Action: action, Deployment: spec}, &op)
	if err != nil {
		return op, err
	}
	if !validOperation(op, plan, node, action) {
		return op, errors.New("mismatched bare-metal operation receipt")
	}
	id := op.ID
	op = operations.Operation{}
	err = c.request(ctx, projecthttp.Request{
		Target: c.project.JoinPath("operations", id), Method: http.MethodGet, Status: http.StatusOK,
	}, nil, &op)
	if err == nil && (op.ID != id || !validOperation(op, plan, node, action)) {
		err = errors.New("mismatched bare-metal operation readback")
	}
	return op, err
}

func validOperation(op operations.Operation, plan Plan, node Node, action string) bool {
	return op.ID != "" && op.ResourceKind == "bare-metal" && op.AssetID == node.SystemID &&
		op.Account == node.Account && op.Region == plan.Site && op.Action == action
}

func operationProgress(status string) error {
	switch status {
	case "awaiting_approval", "queued", "applying", "observing", "succeeded":
		return nil
	default:
		return fmt.Errorf("operation requires review: %s", status)
	}
}

func (c Cloud) AdvanceBatch(ctx context.Context, plan Plan, nodes []Node) ([]PXEProgress, error) {
	var untouched []Node
	for _, node := range nodes {
		if node.PXE == nil {
			return nil, fmt.Errorf("%s has no approved PXE target", node.Name)
		}
		_, err := c.findOperation(ctx, plan, node, "stage-bare-metal-pxe")
		var status *projecthttp.StatusError
		if errors.As(err, &status) && status.Status == http.StatusNotFound {
			untouched = append(untouched, node)
		} else if err != nil {
			return nil, err
		}
	}
	if len(untouched) != 0 {
		if _, err := c.Preflight(ctx, plan, untouched, time.Now()); err != nil {
			return nil, err
		}
	}
	progress := make([]PXEProgress, 0, len(nodes))
	var failures error
	for _, node := range nodes {
		entry, err := c.AdvancePXE(ctx, plan, node)
		progress = append(progress, entry)
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("%s: %w", node.Name, err))
		}
		if ctx.Err() != nil {
			break
		}
	}
	return progress, failures
}

func (c Cloud) Installed(ctx context.Context, plan Plan, node Node) error {
	if node.PXE == nil {
		return nil
	}
	stage, err := c.findOperation(ctx, plan, node, "stage-bare-metal-pxe")
	if err != nil {
		return err
	}
	boot, err := c.findOperation(ctx, plan, node, "power-on-bare-metal")
	if err != nil {
		return err
	}
	if stage.Status != "succeeded" || boot.Status != "succeeded" || boot.BareMetalDeployment == nil ||
		boot.BareMetalDeployment.Deployment == nil {
		return errors.New("installation not confirmed")
	}
	d := boot.BareMetalDeployment.Deployment
	if d.State != "installed" || d.StageOperation != stage.ID || d.BootOperation != boot.ID ||
		d.Site != plan.Site || d.Account != node.Account || d.SystemID != node.SystemID ||
		d.ImageSHA256 != node.PXE.ImageSHA256 || d.Installer != node.PXE.Installer ||
		d.RecordedAt == nil || !shaPattern.MatchString(d.EvidenceSHA256) {
		return errors.New("installation evidence mismatch")
	}
	return nil
}

func (c Cloud) findOperation(ctx context.Context, plan Plan, node Node, action string) (operations.Operation, error) {
	var receipt operations.AdmissionReceipt
	var op operations.Operation
	if err := c.request(ctx, projecthttp.Request{
		Target: c.project.JoinPath("operations", "by-idempotency-key"), Method: http.MethodGet, Status: http.StatusOK,
		Key: plan.operationKey(node, action),
	}, nil, &receipt); err != nil {
		return op, err
	}
	if receipt.ID == "" {
		return op, errors.New("missing operation reference")
	}
	err := c.request(ctx, projecthttp.Request{
		Target: c.project.JoinPath("operations", receipt.ID), Method: http.MethodGet, Status: http.StatusOK,
	}, nil, &op)
	if err == nil && (op.ID != receipt.ID || !validOperation(op, plan, node, action)) {
		err = errors.New("mismatched bare-metal operation readback")
	}
	return op, err
}
