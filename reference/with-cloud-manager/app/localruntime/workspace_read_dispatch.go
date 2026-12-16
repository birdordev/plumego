package localruntime

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"

	"with-cloud-manager/internal/identity"
)

func (s Store) claimWorkspaceRead(ctx context.Context, token string, scope identity.Scope, connector string, sources workspaceSources) (workspaceClaim, error) {
	var result workspaceClaim
	if sources.Items == nil || len(sources.Items) > maxWorkspaceSources {
		return result, ErrInvalid
	}
	config := make(map[string]string, len(sources.Items))
	legacySources := make(map[string]string, len(sources.Items))
	readScopes := make(map[string]workspaceReadScopeEntry, len(sources.Items))
	readerScopes := make(map[string]workspaceReadScopeEntry, len(sources.Items))
	managedScopes := make(map[string]workspaceReadScopeEntry, len(sources.Items))
	keys := make(map[string]string, len(sources.Items))
	policyKeys := make(map[string]string, len(sources.Items))
	recycle := make(map[string]bool, len(sources.Items))
	uploads := make(map[string]bool, len(sources.Items))
	copies := make(map[string]bool, len(sources.Items))
	moves := make(map[string]bool, len(sources.Items))
	archives := make(map[string]bool, len(sources.Items))
	tarGzip := make(map[string]bool, len(sources.Items))
	writeActions := make(map[string]workspaceWriteActions, len(sources.Items))
	writePaths := make(map[string]workspaceWritePaths, len(sources.Items))
	for _, source := range sources.Items {
		if !validLabel.MatchString(source.Name) || !validSHA(source.Generation) || config[source.Name] != "" {
			return result, ErrInvalid
		}
		config[source.Name] = source.Generation
		if source.ArchiveTarGzip {
			if !source.allowsAction("archive") && !source.allowsAction("extract") {
				return result, ErrInvalid
			}
			tarGzip[source.Name] = true
		}
		if source.Writers != nil || source.Reviewers != nil {
			// 独立保存以防止旧版 API 根据旧授权路径处理这些工作区。
			managedScopes[source.Name] = workspaceReadScopeEntry{Generation: source.Generation,
				Paths: source.ReadPaths, Readers: source.Readers, Writers: source.Writers, Reviewers: source.Reviewers}
		} else if source.Readers != nil {
			readerScopes[source.Name] = workspaceReadScopeEntry{Generation: source.Generation, Paths: source.ReadPaths, Readers: source.Readers}
		} else if source.ReadPaths == nil {
			legacySources[source.Name] = source.Generation
		} else {
			readScopes[source.Name] = workspaceReadScopeEntry{Generation: source.Generation, Paths: source.ReadPaths}
		}
		if source.WritePaths != nil && (source.WriteActions == nil || !source.WritePaths.matches(*source.WriteActions)) {
			return result, ErrInvalid
		}
		if source.WriteActions != nil {
			if !source.WriteActions.valid() || source.WriteActions.needsKey() != (len(source.WritePublicKey) != 0) ||
				source.Recycle || source.Copy || source.Move || source.Archive || source.Upload {
				return result, ErrInvalid
			}
			actions := slices.Clone(*source.WriteActions)
			slices.Sort(actions)
			writeActions[source.Name] = actions
		}
		if len(source.WritePublicKey) != 0 {
			if !validWorkspaceKey(source.WritePublicKey) {
				return result, ErrInvalid
			}
			key := base64.StdEncoding.EncodeToString(source.WritePublicKey)
			if source.WriteActions != nil {
				policyKeys[source.Name] = key
			}
			if source.WritePaths == nil && source.allowsAction("edit") {
				keys[source.Name] = key
			}
		}
		if source.WritePaths != nil {
			writePaths[source.Name] = source.WritePaths
			// 旧版 API 只看到空白动作集，避免将有路径限制的操作解释为全工作区授权。
			writeActions[source.Name] = workspaceWriteActions{}
			continue
		}
		if source.allowsAction("trash") && source.allowsAction("restore") {
			recycle[source.Name] = true
		}
		if source.allowsAction("copy") {
			copies[source.Name] = true
		}
		if source.allowsAction("move") {
			moves[source.Name] = true
		}
		if source.allowsAction("archive") && source.allowsAction("extract") {
			archives[source.Name] = true
		}
		if source.allowsAction("upload") {
			if len(source.WritePublicKey) == 0 {
				return result, ErrInvalid
			}
			uploads[source.Name] = true
		}
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return result, err
	}
	legacyBytes, err := json.Marshal(legacySources)
	if err != nil {
		return result, err
	}
	readScopeBytes, err := json.Marshal(readScopes)
	if err != nil {
		return result, err
	}
	readerScopeBytes, err := json.Marshal(readerScopes)
	if err != nil {
		return result, err
	}
	managedScopeBytes, err := json.Marshal(managedScopes)
	if err != nil {
		return result, err
	}
	keyBytes, err := json.Marshal(keys)
	if err != nil {
		return result, err
	}
	recycleBytes, err := json.Marshal(recycle)
	if err != nil {
		return result, err
	}
	uploadBytes, err := json.Marshal(uploads)
	if err != nil {
		return result, err
	}
	copyBytes, err := json.Marshal(copies)
	if err != nil {
		return result, err
	}
	moveBytes, err := json.Marshal(moves)
	if err != nil {
		return result, err
	}
	archiveBytes, err := json.Marshal(archives)
	if err != nil {
		return result, err
	}
	actionBytes, err := json.Marshal(writeActions)
	if err != nil {
		return result, err
	}
	policyKeyBytes, err := json.Marshal(policyKeys)
	if err != nil {
		return result, err
	}
	pathBytes, err := json.Marshal(writePaths)
	if err != nil {
		return result, err
	}
	tarGzipBytes, err := json.Marshal(tarGzip)
	if err != nil {
		return result, err
	}
	err = s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, _ identity.Scope) error {
		args := []any{scope.Tenant, scope.Project, connector, raw}
		if _, err := tx.ExecContext(ctx, `WITH refreshed AS (INSERT INTO cmp_local_workspace_catalogs AS w
			(tenant_id,project_id,connector_id,sources,write_keys,recycle_sources,upload_sources,copy_sources,move_sources,
			 archive_sources,write_actions,policy_write_keys,write_paths,read_scopes,reader_scopes,managed_scopes,tar_gzip_sources,observed_at)
			VALUES ($1,$2,$3,$4::jsonb,$5::jsonb,$6::jsonb,$7::jsonb,$8::jsonb,$9::jsonb,$10::jsonb,$11::jsonb,
				$12::jsonb,$13::jsonb,$14::jsonb,$15::jsonb,$16::jsonb,$17::jsonb,statement_timestamp())
			ON CONFLICT (tenant_id,project_id,connector_id) DO UPDATE SET sources=EXCLUDED.sources,write_keys=EXCLUDED.write_keys,
			recycle_sources=EXCLUDED.recycle_sources,upload_sources=EXCLUDED.upload_sources,copy_sources=EXCLUDED.copy_sources,
			move_sources=EXCLUDED.move_sources,archive_sources=EXCLUDED.archive_sources,
			write_actions=EXCLUDED.write_actions,policy_write_keys=EXCLUDED.policy_write_keys,
			write_paths=EXCLUDED.write_paths,read_scopes=EXCLUDED.read_scopes,reader_scopes=EXCLUDED.reader_scopes,managed_scopes=EXCLUDED.managed_scopes,
			tar_gzip_sources=EXCLUDED.tar_gzip_sources,observed_at=EXCLUDED.observed_at
			WHERE w.sources<>EXCLUDED.sources OR w.write_keys<>EXCLUDED.write_keys OR w.recycle_sources<>EXCLUDED.recycle_sources
			OR w.upload_sources<>EXCLUDED.upload_sources OR w.copy_sources<>EXCLUDED.copy_sources OR w.move_sources<>EXCLUDED.move_sources
			OR w.archive_sources<>EXCLUDED.archive_sources OR w.tar_gzip_sources<>EXCLUDED.tar_gzip_sources
			OR w.write_actions<>EXCLUDED.write_actions OR w.policy_write_keys<>EXCLUDED.policy_write_keys
			OR w.write_paths<>EXCLUDED.write_paths OR w.read_scopes<>EXCLUDED.read_scopes
			OR w.reader_scopes<>EXCLUDED.reader_scopes OR w.managed_scopes<>EXCLUDED.managed_scopes
			OR w.observed_at<statement_timestamp()-interval '30 seconds' RETURNING 1)
			DELETE FROM cmp_local_workspace_reads r WHERE `+workspaceReadScope+`
			AND EXISTS (SELECT FROM refreshed)
			AND r.read_scope IS DISTINCT FROM (($14::jsonb || $15::jsonb || $16::jsonb)->(r.input->>'workspace'))`,
			scope.Tenant, scope.Project, connector, legacyBytes, keyBytes, recycleBytes, uploadBytes,
			copyBytes, moveBytes, archiveBytes, actionBytes, policyKeyBytes, pathBytes, readScopeBytes, readerScopeBytes, managedScopeBytes, tarGzipBytes); err != nil {
			return err
		}
		lease := rand.Text()
		hash := sha256.Sum256([]byte(lease))
		var job []byte
		err := tx.QueryRowContext(ctx, `UPDATE cmp_local_workspace_reads r SET
			status='claimed',lease_hash=$5,lease_until=LEAST(r.expires_at,statement_timestamp()+
				CASE WHEN r.input->>'action'='digest' THEN interval '45 seconds' ELSE interval '20 seconds' END)
			WHERE `+workspaceReadScope+` AND r.id=(
				SELECT r.id FROM cmp_local_workspace_reads r WHERE `+workspaceReadScope+`
				AND r.expires_at>statement_timestamp()+interval '15 seconds'
				AND (r.status='pending' OR r.status='claimed' AND r.lease_until<=statement_timestamp())
				AND $4::jsonb->>(r.input->>'workspace')=r.input->>'generation'
				AND r.read_scope IS NOT DISTINCT FROM (($6::jsonb || $7::jsonb || $8::jsonb)->(r.input->>'workspace'))
				AND `+workspaceRequesterActive+` ORDER BY r.expires_at,r.id LIMIT 1)
			RETURNING r.input`, append(args, hash[:], readScopeBytes, readerScopeBytes, managedScopeBytes)...).Scan(&job)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		result.Lease = lease
		return json.Unmarshal(job, &result.Work)
	})
	return result, err
}

func (s Store) settleWorkspaceRead(ctx context.Context, token string, scope identity.Scope, connector, id string, receipt WorkspaceReadReceipt) error {
	if !workspaceJobID.MatchString(id) || !receipt.valid() {
		return ErrInvalid
	}
	var raw []byte
	if receipt.Sealed != nil {
		var err error
		raw, err = json.Marshal(receipt.Sealed)
		if err != nil {
			return err
		}
	}
	hash := sha256.Sum256([]byte(receipt.Lease))
	return s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, actor identity.Scope) error {
		args := []any{scope.Tenant, scope.Project, connector, id, hash[:], receipt.Status, raw}
		var updated string
		err := tx.QueryRowContext(ctx, `UPDATE cmp_local_workspace_reads r SET status=$6,sealed=$7::jsonb
			WHERE `+workspaceReadScope+` AND r.id=$4 AND r.lease_hash=$5
			AND r.status='claimed' AND r.lease_until>statement_timestamp() AND r.expires_at>statement_timestamp()
			AND `+workspaceRequesterActive+` AND `+currentWorkspaceReadScope+`
			RETURNING r.id`, args...).Scan(&updated)
		if errors.Is(err, sql.ErrNoRows) {
			var same bool
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM cmp_local_workspace_reads r
				WHERE `+workspaceReadScope+` AND r.id=$4 AND r.lease_hash=$5 AND r.status=$6
				AND r.sealed IS NOT DISTINCT FROM $7::jsonb AND r.expires_at>statement_timestamp()
				AND `+workspaceRequesterActive+` AND `+currentWorkspaceReadScope+`)`, args...).Scan(&same)
			if err == nil && !same {
				return ErrConflict
			}
			return err
		}
		if err != nil {
			return err
		}
		return recordChange(ctx, tx, actor, id, "workspace_read_"+receipt.Status)
	})
}

func PruneWorkspaceReads(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM cmp_local_workspace_reads r
		WHERE (r.tenant_id,r.project_id)=($1,$2) AND (r.expires_at<=statement_timestamp() OR NOT `+workspaceRequesterActive+`)`, tenant, project)
	return err
}
