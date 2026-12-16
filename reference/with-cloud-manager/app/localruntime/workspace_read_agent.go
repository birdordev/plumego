package localruntime

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/delivery"
)

type openedWorkspace struct {
	source WorkspaceSource
	reader *delivery.WorkspaceReader
}

func validWorkspaceMounts(mounts []workspaceMount) bool {
	if len(mounts) > maxWorkspaceSources {
		return false
	}
	seen := make(map[string]bool, len(mounts))
	var policyBytes int
	for _, mount := range mounts {
		if !validLabel.MatchString(mount.Name) || !cleanAbsolute(mount.Profile) || seen[mount.Name] ||
			mount.EditKeyFile != "" && !cleanAbsolute(mount.EditKeyFile) || mount.AllowUpload && mount.EditKeyFile == "" {
			return false
		}
		if mount.WriteActions != nil && (!mount.WriteActions.valid() ||
			mount.AllowArchive || mount.AllowCopy || mount.AllowMove || mount.AllowUpload || mount.AllowRecycle ||
			mount.WriteActions.needsKey() != (mount.EditKeyFile != "")) {
			return false
		}
		if !mount.WritePaths.matches(mount.WriteActions) {
			return false
		}
		if mount.WritePaths != nil {
			raw, err := json.Marshal(mount.WritePaths)
			if err != nil {
				return false
			}
			policyBytes += len(raw)
			if policyBytes > maxWorkspaceCatalogBytes/2 {
				return false
			}
		}
		for _, prefix := range mount.ReadPaths {
			policyBytes += len(prefix) + 6
		}
		for _, grants := range []workspaceReaderIDs{mount.Readers, mount.Writers, mount.Reviewers} {
			for _, principal := range grants {
				policyBytes += len(principal) + 4
			}
		}
		if policyBytes > maxWorkspaceCatalogBytes/2 {
			return false
		}
		seen[mount.Name] = true
	}
	return true
}

func (a agent) pollWorkspaceRead(ctx context.Context) error {
	return followWorkspaceRanges(ctx, a.pollWorkspaceBatch)
}

// 仅在已交付分段后短暂追读。每批重新读取凭据、挂载与授权，空闲后交还常规监控循环。
func followWorkspaceRanges(ctx context.Context, poll func(context.Context) (bool, error)) error {
	var delay time.Duration
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		active, err := poll(ctx)
		if err != nil {
			return err
		}
		switch {
		case active:
			delay = 150 * time.Millisecond
		case delay == 0 || delay >= 600*time.Millisecond:
			return nil
		default:
			delay *= 2
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (a agent) pollWorkspaceBatch(ctx context.Context) (active bool, retErr error) {
	token, err := a.token()
	if err != nil {
		return active, err
	}
	mounts, sources, mountErr := openWorkspaceMounts(a.config.Workspaces)
	defer func() {
		retErr = errors.Join(retErr, mountErr)
		for _, mount := range mounts {
			retErr = errors.Join(retErr, mount.reader.Close())
		}
	}()
	body, err := json.Marshal(sources)
	if err != nil {
		return active, err
	}
	target := a.target.JoinPath("file-workspaces")
	started := time.Now()
	for range 8 {
		handled, ranged, err := a.readNextWorkspace(ctx, token, target, body, mounts)
		active = active || ranged
		if err != nil || !handled || time.Since(started) >= 4*time.Second {
			return active, err
		}
	}
	return active, nil
}

func (a agent) readNextWorkspace(ctx context.Context, token string, target *url.URL, body []byte, mounts map[string]openedWorkspace) (handled, ranged bool, err error) {
	var response bytes.Buffer
	if err := projecthttp.Run(ctx, projecthttp.Request{Target: target.JoinPath("claim"), Method: http.MethodPost,
		Status: http.StatusOK, Body: body}, token, nil, &response, a.transport); err != nil {
		return false, false, err
	}
	var job workspaceClaim
	if json.Unmarshal(response.Bytes(), &job) != nil {
		return false, false, errObservation
	}
	if job.Work == nil {
		return false, false, nil
	}
	work := *job.Work
	if !work.valid() || !validLabel.MatchString(job.Lease) || len(job.Lease) < 24 {
		return false, false, errObservation
	}
	receipt := WorkspaceReadReceipt{Lease: job.Lease, Status: "unavailable"}
	if mount, ok := mounts[work.Workspace]; ok && mount.source.Generation == work.Generation {
		budget := 8 * time.Second
		if work.Action == "digest" && mount.source.allowsSizedDigest(work.Path) {
			budget = 30 * time.Second
		}
		readCtx, cancel := context.WithTimeout(ctx, budget)
		sealed, err := executeWorkspaceRead(readCtx, mount, work)
		cancel()
		if err == nil {
			receipt.Status, receipt.Sealed = "ready", sealed
		}
	}
	err = a.publishWorkspaceRead(ctx, token, work.ID, receipt)
	return true, err == nil && work.Action == "range" && receipt.Status == "ready", err
}

func openWorkspaceMounts(config []workspaceMount) (map[string]openedWorkspace, workspaceSources, error) {
	mounts := make(map[string]openedWorkspace, len(config))
	sources := workspaceSources{Items: make([]WorkspaceSource, 0, len(config))}
	var mountErr error
	for _, item := range config {
		reader, err := delivery.OpenWorkspaceReader(item.Profile)
		if err != nil {
			mountErr = errors.Join(mountErr, fmt.Errorf("workspace %s profile: %w", item.Name, errObservation))
			continue
		}
		info, err := reader.Identity()
		var generation string
		if err == nil {
			generation = trafficFileID(info)
		}
		if generation == "" {
			mountErr = errors.Join(mountErr, fmt.Errorf("workspace %s identity: %w", item.Name, errObservation), reader.Close())
			continue
		}
		source := WorkspaceSource{Name: item.Name, Generation: generation, ReadPaths: item.ReadPaths, Readers: item.Readers, Writers: item.Writers, Reviewers: item.Reviewers, Recycle: item.AllowRecycle,
			Copy: item.AllowCopy, Move: item.AllowMove, Archive: item.AllowArchive}
		if item.WriteActions != nil {
			actions := slices.Clone(item.WriteActions)
			slices.Sort(actions)
			source.WriteActions = &actions
		}
		if item.WritePaths != nil {
			source.WritePaths = maps.Clone(item.WritePaths)
		}
		source.ArchiveTarGzip = source.allowsAction("archive") || source.allowsAction("extract")
		if item.EditKeyFile != "" {
			if key, err := loadWorkspaceEditKey(item.EditKeyFile); err == nil {
				source.WritePublicKey = key.PublicKey().Bytes()
				source.Upload = item.AllowUpload
			} else {
				mountErr = errors.Join(mountErr, fmt.Errorf("workspace %s write key: %w", item.Name, errObservation))
				if source.WriteActions != nil {
					*source.WriteActions = slices.DeleteFunc(*source.WriteActions, func(action string) bool {
						return action == "edit" || action == "upload"
					})
				}
				delete(source.WritePaths, "edit")
				delete(source.WritePaths, "upload")
			}
		}
		mounts[item.Name] = openedWorkspace{source: source, reader: reader}
		sources.Items = append(sources.Items, source)
	}
	return mounts, sources, mountErr
}

func executeWorkspaceRead(ctx context.Context, mount openedWorkspace, work WorkspaceReadInput) (*WorkspaceEnvelope, error) {
	if !mount.source.ReadPaths.allowsRequest(work) {
		return nil, ErrConflict
	}
	info, err := mount.reader.Identity()
	if err != nil || trafficFileID(info) != work.Generation {
		return nil, errObservation
	}
	var result workspaceReadResult
	switch work.Action {
	case "list":
		var visible func(string, bool) bool
		if mount.source.ReadPaths != nil {
			visible = func(name string, directory bool) bool {
				candidate := path.Join(work.Path, name)
				if directory {
					return mount.source.ReadPaths.allowsDirectory(candidate)
				}
				return mount.source.ReadPaths.allowsFile(candidate)
			}
		}
		page, err := mount.reader.ListVisible(ctx, work.Path, work.listOptions(), visible)
		if err != nil {
			return nil, err
		}
		result.Page = &page
	case "range":
		part, err := mount.reader.ReadRange(ctx, work.Path, work.Offset, work.Revision)
		if err != nil {
			return nil, err
		}
		result.Range = &part
	case "digest":
		if !mount.source.allowsAction("trash") && !mount.source.allowsAction("copy") && !mount.source.allowsAction("move") &&
			!mount.source.allowsAction("archive") && !mount.source.allowsAction("extract") {
			return nil, errObservation
		}
		if mount.source.allowsSizedDigest(work.Path) {
			digest, size, err := mount.reader.TransferDigest(ctx, work.Path)
			if err != nil {
				return nil, err
			}
			result.Digest, result.Size = digest, &size
		} else {
			digest, err := mount.reader.FileDigest(ctx, work.Path)
			if err != nil {
				return nil, err
			}
			result.Digest = digest
		}
	case "read":
		file, err := mount.reader.ReadText(work.Path)
		if err != nil {
			return nil, err
		}
		result.Text = &workspaceReadText{Path: file.Path, Body: []byte(file.Text), SHA256: file.SHA256}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err = mount.reader.Identity()
	if err != nil || trafficFileID(info) != work.Generation {
		return nil, errObservation
	}
	return sealWorkspaceRead(work, result)
}

func (a agent) publishWorkspaceRead(ctx context.Context, token, id string, receipt WorkspaceReadReceipt) error {
	body, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	target := a.target.JoinPath("file-workspaces", "receipts", id)
	return projecthttp.Run(ctx, projecthttp.Request{Target: target, Method: http.MethodPut, Status: http.StatusOK,
		Body: body}, token, nil, io.Discard, a.transport)
}

func workspaceReadContext(input WorkspaceReadInput) string {
	fields := []string{"plumego.workspace.read.v1", input.ID, input.Workspace,
		input.Generation, input.Action, input.Path, input.After}
	if input.Action == "range" {
		fields[0] = "plumego.workspace.range.v1"
		fields = append(fields, strconv.FormatInt(input.Offset, 10), input.Revision)
	}
	if input.Filter != "" || input.Descending {
		fields[0] = "plumego.workspace.read.v2"
		fields = append(fields, input.Filter, strconv.FormatBool(input.Descending))
	}
	return strings.Join(fields, "\x00")
}

func sealWorkspaceRead(input WorkspaceReadInput, payload workspaceReadResult) (*WorkspaceEnvelope, error) {
	private, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	info := workspaceReadContext(input)
	gcm, err := workspaceCipher(private, input.PublicKey, info)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	clear, err := json.Marshal(payload)
	if err != nil || len(clear)+gcm.Overhead() > maxWorkspaceCiphertext {
		return nil, errObservation
	}
	return &WorkspaceEnvelope{PublicKey: private.PublicKey().Bytes(), Nonce: nonce,
		Data: gcm.Seal(nil, nonce, clear, []byte(info))}, nil
}

func workspaceCipher(private *ecdh.PrivateKey, public []byte, info string) (cipher.AEAD, error) {
	peer, err := ecdh.P256().NewPublicKey(public)
	if err != nil {
		return nil, err
	}
	shared, err := private.ECDH(peer)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, shared, nil, info, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
