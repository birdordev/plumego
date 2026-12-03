package inventory

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"unicode"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const maxRemoteProjectBindings = 128

type RemoteProjectBinding struct {
	RemoteProject string `json:"remote_project"`
	TargetProject string `json:"target_project"`
}

func normalizeRemoteBindings(vendor string, input []RemoteProjectBinding) ([]RemoteProjectBinding, bool) {
	if len(input) > maxRemoteProjectBindings {
		return nil, false
	}
	bindings := slices.Clone(input)
	slices.SortFunc(bindings, func(a, b RemoteProjectBinding) int {
		return cmp.Compare(a.RemoteProject, b.RemoteProject)
	})
	for index, binding := range bindings {
		if !provider.ValidRemoteProject(vendor, binding.RemoteProject) || binding.TargetProject == "" ||
			len(binding.TargetProject) > 256 || strings.IndexFunc(binding.TargetProject, unicode.IsControl) >= 0 ||
			(index > 0 && bindings[index-1].RemoteProject == binding.RemoteProject) {
			return nil, false
		}
	}
	return bindings, true
}

const wantedRemoteBindings = `jsonb_to_recordset($3::jsonb) AS w(remote_project text,target_project text)`

func writeRemoteProjectBindings(ctx context.Context, tx *sql.Tx, actor identity.Scope, account string, bindings []RemoteProjectBinding) error {
	raw, err := json.Marshal(bindings)
	if err != nil {
		return err
	}
	args := []any{actor.Tenant, account, string(raw)}
	if _, err := tx.ExecContext(ctx, `DELETE FROM cmp_asset_remote_project_bindings AS b
		WHERE (b.tenant_id,b.account_id)=($1,$2) AND NOT EXISTS (
			SELECT 1 FROM `+wantedRemoteBindings+` WHERE w.remote_project=b.remote_project)`, args...); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cmp_asset_remote_project_bindings AS b (tenant_id,account_id,remote_project,project_id)
		SELECT $1,$2,w.remote_project,w.target_project FROM `+wantedRemoteBindings+`
		ON CONFLICT (tenant_id,account_id,remote_project) DO UPDATE SET project_id=EXCLUDED.project_id
		WHERE b.project_id IS DISTINCT FROM EXCLUDED.project_id`, args...)
	return err
}
