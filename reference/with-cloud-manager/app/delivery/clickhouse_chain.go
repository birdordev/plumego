package delivery

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const clickHouseChainEngine = "clickhouse-chain"
const clickHouseChainLimit = 12

var errClickHouseChain = errors.New("cannot verify the ClickHouse incremental backup chain")

type ClickHouseChainProfile struct {
	ClickHouseSnapshotProfile
	BaseID     string `json:"base_id,omitempty"`
	BaseSHA256 string `json:"base_manifest_sha256,omitempty"`
}

type ClickHouseChainPart struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

type ClickHouseChainIndex struct {
	NativeRoot string                `json:"native_root"`
	Parts      []ClickHouseChainPart `json:"parts"`
}

type ClickHouseChainReceipt struct {
	Manifest SnapshotManifest     `json:"manifest"`
	Chain    ClickHouseChainIndex `json:"chain"`
}

func loadClickHouseChain(path string) (ClickHouseChainProfile, error) {
	var p ClickHouseChainProfile
	if err := DecodeFile(path, &p); err != nil {
		return p, err
	}
	if !p.validSource() || !namePattern.MatchString(p.Name) || !namePattern.MatchString(p.BackupID) ||
		!p.validObject() || privateDirectory(p.Repository) != nil || !validUnitPath(p.BackupPath) ||
		(p.BaseID == "" && p.BaseSHA256 != "" || p.BaseID != "" && (!namePattern.MatchString(p.BaseID) ||
			p.BaseID == p.BackupID || !hexDigestPattern.MatchString(p.BaseSHA256))) {
		return p, errClickHouseChain
	}
	return p, nil
}

func (p ClickHouseChainProfile) matches(meta SnapshotManifest) bool {
	return meta.Engine == clickHouseChainEngine && meta.Source == p.Name && meta.Image == p.Image && meta.Database == p.object()
}

func (p ClickHouseChainProfile) nativeRoot(first string) string {
	return filepath.Join(p.BackupPath, "plumego-chain-"+p.Name+"-"+first)
}

func clickHouseChainZIP(id string) string { return id + ".zip" }

func BackupClickHouseChain(ctx context.Context, profile string) (_ ClickHouseChainReceipt, retErr error) {
	p, err := loadClickHouseChain(profile)
	if err != nil {
		return ClickHouseChainReceipt{}, err
	}
	started, err := p.incarnation(ctx)
	if err != nil {
		return ClickHouseChainReceipt{}, err
	}
	stage, err := os.MkdirTemp(p.Repository, ".delivery-clickhouse-chain-")
	if err != nil {
		return ClickHouseChainReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	index := ClickHouseChainIndex{NativeRoot: p.nativeRoot(p.BackupID)}
	if p.BaseID != "" {
		_, index, err = p.unpackChain(ctx, p.BaseID, p.BaseSHA256, stage)
		if err != nil || len(index.Parts) >= clickHouseChainLimit {
			return ClickHouseChainReceipt{}, errClickHouseChain
		}
		for _, part := range index.Parts {
			if part.ID == p.BackupID {
				return ClickHouseChainReceipt{}, errClickHouseChain
			}
		}
	}
	part, err := p.nativeIncrement(ctx, started, index, stage)
	if err != nil {
		return ClickHouseChainReceipt{}, err
	}
	index.Parts = append(index.Parts, part)
	meta, err := writeSnapshot(ctx, p.Repository, SnapshotManifest{ID: p.BackupID, Engine: clickHouseChainEngine,
		EngineID: p.EngineID, Source: p.Name, Image: p.Image, Database: p.object()}, func(out io.Writer) error {
		return writeClickHouseChain(ctx, stage, index, out)
	})
	return ClickHouseChainReceipt{Manifest: meta, Chain: index}, err
}

func StageClickHouseChainRestore(ctx context.Context, profile, destination, manifestSHA string) (_ ClickHouseChainReceipt, retErr error) {
	p, err := loadClickHouseChain(profile)
	if err != nil {
		return ClickHouseChainReceipt{}, err
	}
	if !safeAbsolute(destination) || !namePattern.MatchString(filepath.Base(destination)) ||
		!disjointSnapshotLocations(p.Repository, destination) || !hexDigestPattern.MatchString(manifestSHA) {
		return ClickHouseChainReceipt{}, errClickHouseChain
	}
	parent := filepath.Dir(destination)
	if privateDirectory(parent) != nil {
		return ClickHouseChainReceipt{}, errClickHouseChain
	}
	stage, err := os.MkdirTemp(parent, ".clickhouse-chain-stage-")
	if err != nil {
		return ClickHouseChainReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	meta, index, err := p.unpackChain(ctx, p.BackupID, manifestSHA, stage)
	if err != nil {
		return ClickHouseChainReceipt{}, err
	}
	receipt := ClickHouseChainReceipt{Manifest: meta, Chain: index}
	doc, err := json.Marshal(receipt)
	if err != nil {
		return ClickHouseChainReceipt{}, err
	}
	if err := writeBundleFile(filepath.Join(stage, "restore-receipt.json"), doc); err != nil {
		return ClickHouseChainReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return ClickHouseChainReceipt{}, err
	}
	return receipt, publishSnapshotDirectory(stage, destination)
}

func (p ClickHouseChainProfile) unpackChain(ctx context.Context, id, fingerprint, stage string) (_ SnapshotManifest, _ ClickHouseChainIndex, retErr error) {
	var index ClickHouseChainIndex
	meta, src, err := openSnapshot(p.Repository, id)
	if err != nil {
		return meta, index, err
	}
	defer func() { retErr = errors.Join(retErr, src.Close()) }()
	raw, err := readPrivate(filepath.Join(p.Repository, id, "manifest.json"), 64<<10)
	var pinned SnapshotManifest
	if err != nil {
		return meta, index, err
	}
	if err := decodeSiteJSON(raw, &pinned); err != nil {
		return meta, index, err
	}
	if sum(raw) != fingerprint || pinned != meta || !p.matches(meta) {
		return meta, index, errClickHouseChain
	}
	hash := sha256.New()
	stream := &snapshotWriter{ctx: ctx, dst: hash, limit: meta.Bytes}
	reader := io.TeeReader(io.LimitReader(src, meta.Bytes+1), stream)
	archive := tar.NewReader(reader)
	index, err = p.readChainIndex(archive, id)
	if err != nil {
		return meta, index, err
	}
	for _, part := range index.Parts {
		h, err := archive.Next()
		if err != nil || h.Typeflag != tar.TypeReg || h.Name != clickHouseChainZIP(part.ID) || h.Size != part.Bytes {
			return meta, index, errors.Join(errClickHouseChain, err)
		}
		if err := verifyClickHouseChainPart(archive, stage, h.Name, part); err != nil {
			return meta, index, err
		}
	}
	if _, err := archive.Next(); err != io.EOF {
		return meta, index, errors.Join(errClickHouseChain, err)
	}
	if trailing, err := io.Copy(io.Discard, reader); err != nil || trailing != 0 || stream.written != meta.Bytes ||
		hex.EncodeToString(hash.Sum(nil)) != meta.SHA256 {
		return meta, index, errors.Join(errClickHouseChain, err)
	}
	return meta, index, nil
}

func verifyClickHouseChainPart(r io.Reader, stage, name string, part ClickHouseChainPart) (retErr error) {
	hash := sha256.New()
	var dst io.Writer = hash
	if stage != "" {
		file, err := os.OpenFile(filepath.Join(stage, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, file.Sync(), file.Close()) }()
		dst = io.MultiWriter(file, hash)
	}
	n, err := io.Copy(dst, r)
	if err != nil {
		return err
	}
	if n != part.Bytes || hex.EncodeToString(hash.Sum(nil)) != part.SHA256 {
		return errClickHouseChain
	}
	return nil
}

func (p ClickHouseChainProfile) readChainIndex(archive *tar.Reader, id string) (ClickHouseChainIndex, error) {
	var index ClickHouseChainIndex
	h, err := archive.Next()
	if err != nil || h.Typeflag != tar.TypeReg || h.Name != "chain.json" || h.Size < 1 || h.Size > 16<<10 {
		return index, errors.Join(errClickHouseChain, err)
	}
	raw, err := io.ReadAll(archive)
	if err != nil {
		return index, err
	}
	if err := decodeSiteJSON(raw, &index); err != nil {
		return index, err
	}
	if len(index.Parts) == 0 || len(index.Parts) > clickHouseChainLimit ||
		index.NativeRoot != p.nativeRoot(index.Parts[0].ID) || index.Parts[len(index.Parts)-1].ID != id {
		return index, errClickHouseChain
	}
	var total int64
	seen := make(map[string]bool, len(index.Parts))
	for _, part := range index.Parts {
		if !namePattern.MatchString(part.ID) || seen[part.ID] || !hexDigestPattern.MatchString(part.SHA256) ||
			part.Bytes <= 0 || part.Bytes > maxSnapshotBytes-total {
			return index, errClickHouseChain
		}
		seen[part.ID] = true
		total += part.Bytes
	}
	return index, nil
}

func writeClickHouseChain(ctx context.Context, stage string, index ClickHouseChainIndex, dst io.Writer) (retErr error) {
	archive := tar.NewWriter(dst)
	defer func() { retErr = errors.Join(retErr, archive.Close()) }()
	doc, err := json.Marshal(index)
	if err != nil {
		return err
	}
	if err := archive.WriteHeader(&tar.Header{Name: "chain.json", Typeflag: tar.TypeReg, Size: int64(len(doc)), Mode: 0600}); err != nil {
		return err
	}
	if _, err := archive.Write(doc); err != nil {
		return err
	}
	for _, part := range index.Parts {
		if err := writeClickHouseChainPart(ctx, archive, stage, part); err != nil {
			return err
		}
	}
	return nil
}

func writeClickHouseChainPart(ctx context.Context, archive *tar.Writer, stage string, part ClickHouseChainPart) (retErr error) {
	name := clickHouseChainZIP(part.ID)
	file, err := os.Open(filepath.Join(stage, name))
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if err := archive.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Size: part.Bytes, Mode: 0600}); err != nil {
		return err
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(archive, hash), io.LimitReader(workspaceCopyReader{ctx: ctx, source: file}, part.Bytes+1))
	if err != nil {
		return err
	}
	if n != part.Bytes || hex.EncodeToString(hash.Sum(nil)) != part.SHA256 {
		return fmt.Errorf("%w: file %s differs from its manifest", errClickHouseChain, name)
	}
	return nil
}
