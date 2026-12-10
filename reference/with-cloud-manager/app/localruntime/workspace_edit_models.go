package localruntime

import (
	"crypto/ecdh"
	"crypto/x509"
	"encoding/pem"
	"strings"

	"with-cloud-manager/app/delivery"
)

const WorkspaceEditsMigration = "0397_local_workspace_edits"
const workspaceEditKind = "workspace-text-edit"

type WorkspaceEditInput struct {
	ID          string            `json:"id"`
	Workspace   string            `json:"workspace"`
	Generation  string            `json:"generation"`
	Path        string            `json:"path"`
	Baseline    string            `json:"baseline_sha256"`
	Replacement string            `json:"replacement_sha256"`
	KeySHA256   string            `json:"key_sha256"`
	Sealed      WorkspaceEnvelope `json:"sealed"`
}

func (input WorkspaceEditInput) valid() bool {
	return workspaceJobID.MatchString(input.ID) && validLabel.MatchString(input.Workspace) && validSHA(input.Generation) &&
		delivery.ValidWorkspacePath(input.Path) && input.Path != "." && validSHA(input.Baseline) && validSHA(input.Replacement) &&
		input.Baseline != input.Replacement && validSHA(input.KeySHA256) && input.Sealed.valid((128<<10)+16)
}

func (e WorkspaceEnvelope) valid(limit int) bool {
	return validWorkspaceKey(e.PublicKey) && len(e.Nonce) == 12 && len(e.Data) >= 16 && len(e.Data) <= limit
}

func (input WorkspaceEditInput) plan(fingerprint string) OperationPlan {
	return OperationPlan{Kind: workspaceEditKind, Action: "edit", Target: input.Workspace, Resource: input.Path,
		Generation: input.Generation, SHA256: fingerprint, BaselineSHA256: input.Baseline, ArtifactSHA256: input.Replacement}
}

type workspaceEditPayload struct {
	Sealed WorkspaceEnvelope `json:"sealed"`
}

func workspaceEditContext(scope string, input OperationInput, siteKeySHA256 string) string {
	plan := input.Plan
	return strings.Join([]string{"plumego.workspace.edit.v1", scope, input.ID, plan.Target, plan.Generation,
		plan.Resource, plan.BaselineSHA256, plan.ArtifactSHA256, siteKeySHA256}, "\x00")
}

func loadWorkspaceEditKey(path string) (*ecdh.PrivateKey, error) {
	raw, err := privateFile(path, 4096)
	if err != nil {
		return nil, errConfig
	}
	block, rest := pem.Decode(raw)
	if block == nil || block.Type != "PRIVATE KEY" || len(strings.TrimSpace(string(rest))) != 0 {
		return nil, errConfig
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errConfig
	}
	convert, ok := key.(interface {
		ECDH() (*ecdh.PrivateKey, error)
	})
	if !ok {
		return nil, errConfig
	}
	private, err := convert.ECDH()
	if err != nil || private.Curve() != ecdh.P256() {
		return nil, errConfig
	}
	return private, nil
}
