// Package oci imports digest-pinned image layouts into a site registry.
package oci

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

const (
	imageIndex      = "application/vnd.oci.image.index.v1+json"
	imageManifest   = "application/vnd.oci.image.manifest.v1+json"
	dockerIndex     = "application/vnd.docker.distribution.manifest.list.v2+json"
	dockerManifest  = "application/vnd.docker.distribution.manifest.v2+json"
	manifestAccept  = imageIndex + ", " + imageManifest + ", " + dockerIndex + ", " + dockerManifest
	maxMetadata     = 4 << 20
	maxObjects      = 4096
	maxGraphLinks   = 4 * maxObjects
	maxGraphDepth   = 16
	maxLayoutImages = 256
)

var errLayout = errors.New("invalid or incomplete OCI image layout")

type descriptor struct {
	Digest    string   `json:"digest"`
	Size      int64    `json:"size"`
	MediaType string   `json:"mediaType"`
	Platform  Platform `json:"platform,omitzero"`
}

func (d descriptor) manifest() bool {
	switch d.MediaType {
	case imageIndex, imageManifest, dockerIndex, dockerManifest:
		return true
	default:
		return false
	}
}

func (d descriptor) valid() bool {
	return validDigest(d.Digest) && d.Size >= 0 && d.MediaType != "" && len(d.MediaType) <= 256
}

type manifest struct {
	SchemaVersion int          `json:"schemaVersion"`
	MediaType     string       `json:"mediaType"`
	Manifests     []descriptor `json:"manifests"`
	Config        *descriptor  `json:"config"`
	Layers        []descriptor `json:"layers"`
	Subject       *descriptor  `json:"subject"`
}

type layout struct {
	root     *os.Root
	objects  map[string]descriptor
	runnable map[string]bool
	platform Platform
	order    []descriptor
	roots    []descriptor
}

type Platform struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
}

func validDigest(value string) bool {
	if len(value) != 71 || !strings.HasPrefix(value, "sha256:") {
		return false
	}
	_, err := hex.DecodeString(value[7:])
	return err == nil && value == strings.ToLower(value)
}

func checksum(data []byte) string {
	digest := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(digest[:])
}

func verifyLayout(ctx context.Context, root *os.Root, expected []string, platform Platform, remaining int64) (layout, error) {
	l := layout{root: root, objects: make(map[string]descriptor), runnable: make(map[string]bool), platform: platform}
	var version struct {
		Layout string `json:"imageLayoutVersion"`
	}
	if err := l.decode("oci-layout", 4096, &version); err != nil || version.Layout != "1.0.0" {
		return layout{}, errors.Join(errLayout, err)
	}
	var index manifest
	if err := l.decode("index.json", maxMetadata, &index); err != nil {
		return layout{}, err
	}
	if index.SchemaVersion != 2 || index.MediaType != "" && index.MediaType != imageIndex ||
		len(index.Manifests) == 0 || len(index.Manifests) > maxLayoutImages {
		return layout{}, errLayout
	}
	links := maxGraphLinks
	path := make(map[string]bool)
	for _, digest := range expected {
		// 多个 OCI 引用可以指向同一份镜像。
		rootIndex := slices.IndexFunc(index.Manifests, func(d descriptor) bool { return d.Digest == digest })
		if rootIndex < 0 {
			return layout{}, fmt.Errorf("%w: missing requested manifest %s", errLayout, digest)
		}
		d := index.Manifests[rootIndex]
		for _, other := range index.Manifests[rootIndex+1:] {
			if other.Digest == digest && other != d {
				return layout{}, errLayout
			}
		}
		if err := l.visit(ctx, d, true, path, &remaining, &links); err != nil {
			return layout{}, fmt.Errorf("verify image %s: %w", digest, err)
		}
		if !l.runnable[d.Digest] {
			return layout{}, fmt.Errorf("%w: image %s lacks a %s/%s variant", errLayout, digest, platform.OS, platform.Architecture)
		}
		l.roots = append(l.roots, d)
	}
	return l, nil
}

func (l layout) decode(path string, limit int64, dst any) error {
	data, err := l.read(path, limit)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return errLayout
	}
	return nil
}

func (l *layout) visit(ctx context.Context, d descriptor, isManifest bool, path map[string]bool, remaining *int64, links *int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	*links = *links - 1
	if *links < 0 || len(path) >= maxGraphDepth || path[d.Digest] || !d.valid() || d.manifest() != isManifest {
		return errLayout
	}
	if existing, ok := l.objects[d.Digest]; ok {
		// 同一层允许使用不同的兼容媒体类型，内容和长度须完全一致。
		if existing.Size != d.Size || existing.manifest() != isManifest || isManifest && existing.MediaType != d.MediaType {
			return errLayout
		}
		return nil
	}
	if len(l.objects) >= maxObjects || d.Size > *remaining {
		return fmt.Errorf("%w: verified layout exceeds the import limit", errLayout)
	}
	l.objects[d.Digest] = d
	*remaining -= d.Size
	if isManifest {
		path[d.Digest] = true
		defer delete(path, d.Digest)
		if err := l.visitManifest(ctx, d, path, remaining, links); err != nil {
			return err
		}
	} else if err := l.verifyBlob(ctx, d); err != nil {
		return err
	}
	l.order = append(l.order, d)
	return nil
}

func (l *layout) visitManifest(ctx context.Context, d descriptor, path map[string]bool, remaining *int64, links *int) error {
	data, err := l.metadata(d)
	if err != nil {
		return err
	}
	var m manifest
	if json.Unmarshal(data, &m) != nil || m.SchemaVersion != 2 || m.MediaType != "" && m.MediaType != d.MediaType {
		return errLayout
	}
	if m.Subject != nil {
		if err := l.visit(ctx, *m.Subject, true, path, remaining, links); err != nil {
			return err
		}
	}
	switch d.MediaType {
	case imageIndex, dockerIndex:
		if len(m.Manifests) == 0 || m.Config != nil || m.Layers != nil {
			return errLayout
		}
		for _, child := range m.Manifests {
			if err := l.visit(ctx, child, true, path, remaining, links); err != nil {
				return err
			}
			platform := child.Platform
			eligible := platform == (Platform{}) || platform == l.platform
			l.runnable[d.Digest] = l.runnable[d.Digest] || eligible && l.runnable[child.Digest]
		}
	default:
		if m.Config == nil || m.Layers == nil || m.Manifests != nil {
			return errLayout
		}
		if err := l.visit(ctx, *m.Config, false, path, remaining, links); err != nil {
			return err
		}
		platform, err := l.configPlatform(*m.Config)
		if err != nil {
			return err
		}
		l.runnable[d.Digest] = platform == l.platform
		for _, layer := range m.Layers {
			if err := l.visit(ctx, layer, false, path, remaining, links); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l layout) configPlatform(d descriptor) (Platform, error) {
	var platform Platform
	switch d.MediaType {
	case "application/vnd.oci.image.config.v1+json", "application/vnd.docker.container.image.v1+json":
		data, err := l.metadata(d)
		if err != nil {
			return platform, err
		}
		if json.Unmarshal(data, &platform) != nil {
			return platform, errLayout
		}
	}
	return platform, nil
}

func (l layout) metadata(d descriptor) ([]byte, error) {
	if d.Size > maxMetadata {
		return nil, errLayout
	}
	data, err := l.read(d.path(), d.Size)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != d.Size || checksum(data) != d.Digest {
		return nil, fmt.Errorf("%w: metadata digest mismatch for %s", errLayout, d.Digest)
	}
	return data, nil
}

func (d descriptor) path() string { return "blobs/sha256/" + d.Digest[7:] }

func (l layout) read(path string, limit int64) (_ []byte, retErr error) {
	file, err := l.open(path, limit)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.Join(errLayout, err)
	}
	return data, nil
}

func (l layout) open(path string, limit int64) (*os.File, error) {
	meta, err := l.root.Lstat(path)
	if err != nil || !meta.Mode().IsRegular() || meta.Size() > limit {
		return nil, fmt.Errorf("%w: missing or oversized file %s", errLayout, path)
	}
	file, err := l.root.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open layout file %s: %w", path, err)
	}
	current, err := file.Stat()
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(meta, current) || current.Size() != meta.Size() {
		return nil, errors.Join(errLayout, err, file.Close())
	}
	return file, nil
}

func (l layout) verifyBlob(ctx context.Context, d descriptor) (retErr error) {
	file, err := l.open(d.path(), d.Size)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	digest := sha256.New()
	n, err := io.Copy(digest, io.LimitReader(contextReader{ctx, file}, d.Size+1))
	if err != nil {
		return err
	}
	if n != d.Size || "sha256:"+hex.EncodeToString(digest.Sum(nil)) != d.Digest {
		return fmt.Errorf("%w: blob digest mismatch for %s", errLayout, d.Digest)
	}
	return nil
}

type contextReader struct {
	ctx context.Context
	src io.Reader
}

func (r contextReader) Read(buf []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(buf)
}
