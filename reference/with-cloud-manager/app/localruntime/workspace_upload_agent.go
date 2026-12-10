package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/delivery"
)

func (a agent) applyWorkspaceUpload(ctx context.Context, token string, op Operation, execute bool,
	lease operationLeaseInput, authorize operationGate,
) (string, bool) {
	var selected workspaceMount
	for _, mount := range a.config.Workspaces {
		if mount.Name == op.Plan.Target && mount.AllowUpload {
			selected = mount
			break
		}
	}
	if selected.EditKeyFile == "" {
		return "", false
	}
	reader, err := delivery.OpenWorkspaceReader(selected.Profile)
	if err != nil {
		return "", false
	}
	defer func() { _ = reader.Close() }()
	if !isWorkspaceGeneration(reader, op.Plan.Generation) {
		return "", false
	}
	observe := func() bool {
		hash, err := reader.FileDigest(ctx, op.Plan.Resource)
		return err == nil && hash == op.Plan.ArtifactSHA256 && isWorkspaceGeneration(reader, op.Plan.Generation)
	}
	if op.WriteAuthorizedAt != nil && observe() {
		return "uploaded", false
	}
	if !execute || len(lease.Lease) != 26 || authorize == nil {
		return "", false
	}
	key, err := loadWorkspaceEditKey(selected.EditKeyFile)
	if err != nil {
		return "", false
	}
	initial, err := a.fetchWorkspaceUploadPart(ctx, token, op.ID, lease, -1)
	m := initial.Manifest
	if err != nil || m.operation() != op.OperationInput || m.KeySHA256 != digest(key.PublicKey().Bytes()) {
		return "", false
	}
	fetch := func(call context.Context, offset int64) ([]byte, error) {
		current, err := a.token()
		if err != nil {
			return nil, err
		}
		payload, err := a.fetchWorkspaceUploadPart(call, current, op.ID, lease, offset)
		if err != nil || payload.Manifest != m || payload.Part == nil || payload.Part.Offset != offset {
			return nil, errObservation
		}
		part := payload.Part.Sealed
		info := m.context(a.journalScope, offset)
		cipher, err := workspaceCipher(key, part.PublicKey, info)
		if err != nil {
			return nil, err
		}
		return cipher.Open(nil, part.Nonce, part.Data, []byte(info))
	}
	dispatched, err := reader.PublishUpload(ctx, m.Path, m.SHA256, m.Size, fetch, func(call context.Context) error {
		if !isWorkspaceGeneration(reader, m.Generation) {
			return errObservation
		}
		current, err := loadWorkspaceEditKey(selected.EditKeyFile)
		if err != nil || digest(current.PublicKey().Bytes()) != m.KeySHA256 {
			return errObservation
		}
		return authorize(call)
	})
	if err != nil || !observe() {
		return "", dispatched
	}
	return "uploaded", dispatched
}

func (a agent) fetchWorkspaceUploadPart(ctx context.Context, token, id string, lease operationLeaseInput, offset int64) (workspaceUploadPayload, error) {
	var payload workspaceUploadPayload
	body, err := json.Marshal(workspaceUploadFetch{operationLeaseInput: lease, Offset: offset})
	if err != nil {
		return payload, err
	}
	var response bytes.Buffer
	target := a.target.JoinPath("operations", id, "workspace-upload")
	if err := projecthttp.Run(ctx, projecthttp.Request{Target: target, Method: http.MethodPost, Body: body,
		Status: http.StatusOK, ResponseLimit: workspaceReceiptLimit}, token, nil, &response, a.transport); err != nil {
		return payload, err
	}
	if json.Unmarshal(response.Bytes(), &payload) != nil || !payload.Manifest.valid() ||
		(payload.Part != nil && !payload.Part.Sealed.valid(delivery.WorkspaceRangeBytes+16)) {
		return workspaceUploadPayload{}, errObservation
	}
	return payload, nil
}
