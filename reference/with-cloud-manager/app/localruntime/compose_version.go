package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"with-cloud-manager/internal/identity"
)

func checkComposeOperationVersion(ctx context.Context, tx *sql.Tx, scope identity.Scope, id string, plan OperationPlan) (retErr error) {
	var engine composeProfileEngine
	var resolved ComposePlan
	if plan.Kind == composeVolumeKind {
		manifest, ok := plan.composeVolumeCatalogManifest()
		if !ok {
			return ErrInvalid
		}
		engine = composeProfileEngine{manifest.Target.Runtime, manifest.EngineSHA}
	} else {
		manifest, ok := plan.composeCatalogManifest()
		if !ok {
			return ErrInvalid
		}
		resolved = manifest.Resolved
		engine = composeProfileEngine{manifest.Target.Runtime, resolved.EngineSHA256}
	}
	rows, err := tx.QueryContext(ctx, `SELECT plan->>'artifact_sha256', plan->>'action', status, plan->>'sha256',
		COALESCE((`+composeHistoryManifest+`)#>>'{resolved,engine_sha256}', (`+composeHistoryManifest+`)->>'engine_sha256',''),
		COALESCE((`+composeHistoryManifest+`)#>>'{target,runtime}','')
		FROM cmp_local_operations`+operationScope+` AND (plan->>'kind',plan->>'target',plan->>'version')=($4,$5,$6)
		AND approver IS NOT NULL AND ($4<>'compose-volume' OR plan->>'resource'=$7)`,
		scope.Tenant, scope.Project, id, plan.Kind, plan.Target, plan.Version, plan.Resource)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	deployed := false
	for rows.Next() {
		var artifact, action, status, fingerprint string
		var prior composeProfileEngine
		if err := rows.Scan(&artifact, &action, &status, &fingerprint, &prior.sha, &prior.runtime); err != nil {
			return err
		}
		if prior.sha != "" && prior != engine {
			continue
		}
		if artifact != plan.ArtifactSHA256 {
			return ErrConflict
		}
		if plan.Action != "rollback" || status != operationSucceeded {
			continue
		}
		switch action {
		case "install", "start", "recreate", "rollback":
			if prior.sha != "" {
				deployed = true
				continue
			}
			// 旧 CLI 计划的原始摘要也包含引擎、版本、动作和配置。
			resolved.Action, resolved.PlanSHA256 = action, ""
			raw, err := json.Marshal(resolved)
			if err != nil {
				return err
			}
			deployed = deployed || digest(raw) == fingerprint
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if plan.Action == "rollback" && !deployed {
		return ErrConflict
	}
	return nil
}
