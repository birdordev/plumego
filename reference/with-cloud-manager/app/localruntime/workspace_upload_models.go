package localruntime

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/app/delivery"
)

const WorkspaceUploadsMigration = "0399_local_workspace_uploads"
const WorkspaceTransferLimitMigration = "0404_local_workspace_transfer_limit"
const WorkspaceStreamUploadMigration = "0422_local_workspace_stream_upload_limit"
const workspaceUploadKind = "workspace-blob-upload"
const workspaceUploadQuota = 4
const workspaceUploadByteQuota = delivery.WorkspaceUploadLimit

type WorkspaceUploadManifest struct {
	Size       int64  `json:"size"`
	ID         string `json:"id"`
	Workspace  string `json:"workspace"`
	Generation string `json:"generation"`
	Path       string `json:"path"`
	SHA256     string `json:"sha256"`
	KeySHA256  string `json:"key_sha256"`
}

type WorkspaceUploadState struct {
	Queued     bool      `json:"queued"`
	NextOffset int64     `json:"next_offset"`
	ID         string    `json:"id"`
	ExpiresAt  time.Time `json:"expires_at,omitzero"`
	Submitted  bool      `json:"submitted"`
}

type WorkspaceUploadPart struct {
	Offset int64             `json:"offset"`
	Sealed WorkspaceEnvelope `json:"sealed"`
}

type workspaceUploadFetch struct {
	operationLeaseInput
	Offset int64 `json:"offset"`
}

type workspaceUploadPayload struct {
	Manifest WorkspaceUploadManifest `json:"manifest"`
	Part     *WorkspaceUploadPart    `json:"part,omitempty"`
}

func (m WorkspaceUploadManifest) valid() bool {
	return workspaceJobID.MatchString(m.ID) && validLabel.MatchString(m.Workspace) && validSHA(m.Generation) &&
		delivery.ValidWorkspacePath(m.Path) && validSHA(m.SHA256) && validSHA(m.KeySHA256) &&
		m.Size >= 0 && m.Size <= delivery.WorkspaceUploadLimit
}

func (m WorkspaceUploadManifest) operation() (OperationInput, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return OperationInput{}, err
	}
	return OperationInput{ID: m.ID, Plan: OperationPlan{Kind: workspaceUploadKind, Action: "upload",
		Target: m.Workspace, Resource: m.Path, Generation: m.Generation, ArtifactSHA256: m.SHA256, SHA256: digest(raw), Size: m.Size}}, nil
}

func (m WorkspaceUploadManifest) partSize(offset int64) int64 {
	if offset < 0 || offset%delivery.WorkspaceRangeBytes != 0 || offset >= m.Size {
		return 0
	}
	return min(m.Size-offset, delivery.WorkspaceRangeBytes)
}

func (m WorkspaceUploadManifest) context(scope string, offset int64) string {
	return strings.Join([]string{"plumego.workspace.upload.v1", scope, m.ID, m.Workspace, m.Generation, m.Path,
		m.SHA256, m.KeySHA256, strconv.FormatInt(m.Size, 10), strconv.FormatInt(offset, 10)}, "\x00")
}
