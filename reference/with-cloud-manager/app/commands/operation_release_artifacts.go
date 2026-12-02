package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"unicode"
)

const maxReleaseArtifact = 16 << 20

type releaseArtifact struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

func distinctReleaseCaseArtifacts(records []operationEvidenceRecord) bool {
	type artifactUse struct {
		role, digest string
	}
	type artifactRole struct {
		role string
		releaseArtifact
	}
	paths := make(map[string]artifactUse, len(records)*3)
	digests := make(map[string]string, len(records)*3)
	for _, record := range records {
		files := []artifactRole{
			{"load_profile", record.LoadProfile},
			{"raw_result", record.RawResult},
			{"rollback", record.Rollback},
		}
		if record.WorkloadIsolation != nil {
			files = append(files,
				artifactRole{"workload_isolation_manifest", record.WorkloadIsolation.Manifest},
				artifactRole{"workload_isolation_dispatch", record.WorkloadIsolation.DispatchLog},
				artifactRole{"workload_isolation_fault", record.WorkloadIsolation.FaultResult},
			)
		}
		if record.WorkloadAccessPreflight != nil {
			files = append(files, artifactRole{"workload_access_preflight", *record.WorkloadAccessPreflight})
		}
		if record.WorkloadConvergence != nil {
			files = append(files, artifactRole{"workload_convergence", *record.WorkloadConvergence})
		}
		if record.WorkloadRestart != nil {
			files = append(files, artifactRole{"workload_restart", *record.WorkloadRestart})
		}
		if record.ReceiptLossWitnessSignature != nil {
			files = append(files, artifactRole{"receipt_loss_witness_signature", *record.ReceiptLossWitnessSignature})
		}
		for _, file := range files {
			use := artifactUse{file.role, file.SHA256}
			unique := file.role == "raw_result" || file.role == "receipt_loss_witness_signature" ||
				file.role == "workload_access_preflight" || file.role == "workload_convergence" || file.role == "workload_restart"
			if prior, exists := paths[file.Path]; exists && (prior != use || unique) {
				return false
			}
			if prior, exists := digests[file.SHA256]; exists && (prior != file.role || unique) {
				return false
			}
			paths[file.Path], digests[file.SHA256] = use, file.role
		}
	}
	return true
}

func (a releaseArtifact) valid() bool {
	return len(a.Path) <= 512 && a.Path != "." && fs.ValidPath(a.Path) && !strings.Contains(a.Path, "\\") &&
		strings.IndexFunc(a.Path, unicode.IsControl) < 0 && validReleaseHex(a.SHA256, sha256.Size)
}

type releaseArchive struct {
	root    *os.Root
	digests map[string]string
}

func (a releaseArchive) verify(artifact releaseArtifact) bool {
	digest, found := a.digests[artifact.Path]
	if !found {
		digest = a.hashFile(artifact.Path)
		a.digests[artifact.Path] = digest
	}
	return digest == artifact.SHA256
}

func (a releaseArchive) hashFile(path string) string {
	f, size := a.openFile(path, maxReleaseArtifact)
	if f == nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(f, maxReleaseArtifact+1))
	if err != nil || n != size {
		return ""
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func (a releaseArchive) readVerified(artifact releaseArtifact) ([]byte, bool) {
	return a.readVerifiedWithin(artifact, maxReleaseArtifact)
}

func (a releaseArchive) readVerifiedWithin(artifact releaseArtifact, limit int64) ([]byte, bool) {
	f, size := a.openFile(artifact.Path, limit)
	if f == nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	return data, err == nil && int64(len(data)) == size && releaseSHA256(data) == artifact.SHA256
}

func (a releaseArchive) openFile(path string, limit int64) (*os.File, int64) {
	info, err := a.root.Lstat(path)
	if err != nil || !validReleaseFile(info, limit) {
		return nil, 0
	}
	f, err := a.root.Open(path)
	if err != nil {
		return nil, 0
	}
	opened, err := f.Stat()
	if err != nil || !validReleaseFile(opened, limit) || !os.SameFile(info, opened) {
		_ = f.Close()
		return nil, 0
	}
	return f, opened.Size()
}

func readReleaseFile(path string, limit int64) ([]byte, error) {
	invalid := errors.New("cannot read a bounded regular release file")
	info, err := os.Stat(path)
	if err != nil || !validReleaseFile(info, limit) {
		return nil, invalid
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, invalid
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) == 0 || int64(len(data)) > limit {
		return nil, invalid
	}
	return data, nil
}

func validReleaseFile(info fs.FileInfo, limit int64) bool {
	return info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= limit
}
