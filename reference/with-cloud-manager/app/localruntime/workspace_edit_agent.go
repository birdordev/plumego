package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/delivery"
)

func (a agent) applyWorkspaceEdit(ctx context.Context, token string, op Operation, execute bool, lease operationLeaseInput, authorize operationGate) (string, bool) {
	var selected workspaceMount
	for _, mount := range a.config.Workspaces {
		if mount.Name == op.Plan.Target {
			selected = mount
			break
		}
	}
	if selected.Profile == "" || execute && !selected.allowsAction("edit") {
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
	before, err := reader.ReadText(op.Plan.Resource)
	if err != nil {
		return "", false
	}
	if before.SHA256 == op.Plan.ArtifactSHA256 {
		return "edited", false
	}
	if !execute || before.SHA256 != op.Plan.BaselineSHA256 || len(lease.Lease) != 26 || authorize == nil {
		return "", false
	}
	key, err := loadWorkspaceEditKey(selected.EditKeyFile)
	if err != nil {
		return "", false
	}
	payload, err := a.fetchWorkspaceEdit(ctx, token, op.ID, lease)
	if err != nil {
		return "", false
	}
	keySHA := digest(key.PublicKey().Bytes())
	info := workspaceEditContext(a.journalScope, op.OperationInput, keySHA)
	gcm, err := workspaceCipher(key, payload.Sealed.PublicKey, info)
	if err != nil {
		return "", false
	}
	body, err := gcm.Open(nil, payload.Sealed.Nonce, payload.Sealed.Data, []byte(info))
	if err != nil || digest(body) != op.Plan.ArtifactSHA256 {
		return "", false
	}
	_, dispatched, err := reader.EditText(ctx, op.Plan.Resource, op.Plan.BaselineSHA256, body, func(call context.Context) error {
		if !isWorkspaceGeneration(reader, op.Plan.Generation) {
			return errObservation
		}
		currentKey, err := loadWorkspaceEditKey(selected.EditKeyFile)
		if err != nil || digest(currentKey.PublicKey().Bytes()) != keySHA {
			return errObservation
		}
		return authorize(call)
	})
	if err != nil || !isWorkspaceGeneration(reader, op.Plan.Generation) {
		return "", dispatched
	}
	after, err := reader.ReadText(op.Plan.Resource)
	if err != nil || after.SHA256 != op.Plan.ArtifactSHA256 {
		return "", dispatched
	}
	return "edited", dispatched
}

func isWorkspaceGeneration(reader *delivery.WorkspaceReader, generation string) bool {
	info, err := reader.Identity()
	return err == nil && trafficFileID(info) == generation
}

func (a agent) fetchWorkspaceEdit(ctx context.Context, token, id string, lease operationLeaseInput) (workspaceEditPayload, error) {
	body, err := json.Marshal(lease)
	if err != nil {
		return workspaceEditPayload{}, err
	}
	var response bytes.Buffer
	target := a.target.JoinPath("operations", id, "workspace-payload")
	if err := projecthttp.Run(ctx, projecthttp.Request{Target: target, Method: http.MethodPost, Body: body,
		Status: http.StatusOK, ResponseLimit: workspaceReceiptLimit}, token, nil, &response, a.transport); err != nil {
		return workspaceEditPayload{}, err
	}
	var payload workspaceEditPayload
	if json.Unmarshal(response.Bytes(), &payload) != nil || !payload.Sealed.valid((128<<10)+16) {
		return workspaceEditPayload{}, errObservation
	}
	return payload, nil
}
