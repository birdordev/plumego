package oci

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
)

const MaxImportBytes int64 = 1 << 40

var repositoryName = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)*$`)

type Destination struct {
	Authority  string
	Repository string
	Username   string
	Password   string
	Roots      *x509.CertPool
}

type ImportReport struct {
	Registry          string   `json:"registry"`
	Repository        string   `json:"repository"`
	Platform          Platform `json:"platform"`
	Images            []string `json:"images"`
	VerifiedBlobs     int      `json:"verified_blobs"`
	VerifiedManifests int      `json:"verified_manifests"`
	UploadedBlobs     int      `json:"uploaded_blobs"`
	UploadedManifests int      `json:"uploaded_manifests"`
}

func ValidRepository(name string) bool {
	return len(name) <= 200 && repositoryName.MatchString(name)
}

func Import(ctx context.Context, folder string, expected []string, platform Platform, sizeLimit int64, destination Destination) (_ ImportReport, retErr error) {
	if len(expected) == 0 || len(expected) > maxLayoutImages || sizeLimit < 1 || sizeLimit > MaxImportBytes ||
		platform.OS == "" || platform.Architecture == "" || !filepath.IsAbs(folder) || filepath.Clean(folder) != folder {
		return ImportReport{}, errLayout
	}
	expected = slices.Clone(expected)
	slices.Sort(expected)
	expected = slices.Compact(expected)
	for _, digest := range expected {
		if !validDigest(digest) {
			return ImportReport{}, errLayout
		}
	}
	dir, err := os.Lstat(folder)
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0077 != 0 {
		return ImportReport{}, errors.New("OCI layout must be an owner-only directory")
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return ImportReport{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(dir, info) {
		return ImportReport{}, errors.Join(errLayout, err)
	}
	source, err := verifyLayout(ctx, root, expected, platform, sizeLimit)
	if err != nil {
		return ImportReport{}, err
	}
	registry, err := connectRegistry(destination)
	if err != nil {
		return ImportReport{}, err
	}
	defer registry.client.CloseIdleConnections()
	return registry.importLayout(ctx, source)
}

func (r registry) importLayout(ctx context.Context, source layout) (ImportReport, error) {
	report := ImportReport{Registry: r.base.Host, Repository: r.repository, Platform: source.platform, Images: make([]string, 0, len(source.roots))}
	for _, d := range source.order {
		if d.manifest() {
			pushed, err := r.ensureManifest(ctx, source, d, d.Digest)
			if err != nil {
				return ImportReport{}, fmt.Errorf("import manifest %s: %w", d.Digest, err)
			}
			report.VerifiedManifests++
			if pushed {
				report.UploadedManifests++
			}
			continue
		}
		pushed, err := r.ensureBlob(ctx, source, d)
		if err != nil {
			return ImportReport{}, fmt.Errorf("import blob %s: %w", d.Digest, err)
		}
		report.VerifiedBlobs++
		if pushed {
			report.UploadedBlobs++
		}
	}
	for _, d := range source.roots {
		// 为离线镜像保留确定性的标签，部署仍然使用原始摘要。
		if _, err := r.ensureManifest(ctx, source, d, "sha256-"+d.Digest[7:]); err != nil {
			return ImportReport{}, fmt.Errorf("retain image %s: %w", d.Digest, err)
		}
		report.Images = append(report.Images, r.base.Host+"/"+r.repository+"@"+d.Digest)
	}
	return report, nil
}
