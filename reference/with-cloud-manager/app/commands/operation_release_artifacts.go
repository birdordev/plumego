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

type releaseProofRefs struct {
	paths, digests map[string]bool
}

func (r *releaseProofRefs) add(a releaseArtifact) bool {
	if !a.valid() || r.paths[a.Path] || r.digests[a.SHA256] {
		return false
	}
	if r.paths == nil {
		r.paths, r.digests = make(map[string]bool), make(map[string]bool)
	}
	r.paths[a.Path], r.digests[a.SHA256] = true, true
	return true
}

type releaseCaseArtifact struct {
	role   string
	ref    *releaseArtifact
	unique bool
}

func releaseCaseArtifacts(record *operationEvidenceRecord) []releaseCaseArtifact {
	files := []releaseCaseArtifact{
		{role: "load_profile", ref: &record.LoadProfile},
		{role: "raw_result", ref: &record.RawResult, unique: true},
		{role: "rollback", ref: &record.Rollback},
	}
	if a := record.DatabaseRecoveryData; a != nil {
		files = append(files,
			releaseCaseArtifact{role: "database_recovery_data", ref: &a.Evidence, unique: true},
			releaseCaseArtifact{role: "database_recovery_data_signature", ref: &a.Signature, unique: true},
		)
	}
	if a := record.CacheRecoveryData; a != nil {
		files = append(files,
			releaseCaseArtifact{role: "cache_recovery_data", ref: &a.Evidence, unique: true},
			releaseCaseArtifact{role: "cache_recovery_data_signature", ref: &a.Signature, unique: true},
		)
	}
	if a := record.WorkloadIsolation; a != nil {
		files = append(files,
			releaseCaseArtifact{role: "workload_isolation_manifest", ref: &a.Manifest},
			releaseCaseArtifact{role: "workload_isolation_dispatch", ref: &a.DispatchLog},
			releaseCaseArtifact{role: "workload_isolation_fault", ref: &a.FaultResult},
		)
	}
	if a := record.RedfishPower; a != nil {
		files = append(files,
			releaseCaseArtifact{role: "redfish_power_before", ref: &a.Before, unique: true},
			releaseCaseArtifact{role: "redfish_power_after", ref: &a.After, unique: true},
		)
	}
	if a := record.RedfishPXE; a != nil {
		files = append(files,
			releaseCaseArtifact{role: "redfish_pxe_before", ref: &a.Before, unique: true},
			releaseCaseArtifact{role: "redfish_pxe_after", ref: &a.After, unique: true},
		)
	}
	if a := record.RedfishDeployment; a != nil {
		files = append(files,
			releaseCaseArtifact{role: "redfish_deployment_before", ref: &a.Before, unique: true},
			releaseCaseArtifact{role: "redfish_deployment_after", ref: &a.After, unique: true},
			releaseCaseArtifact{role: "redfish_installation", ref: &a.Installation, unique: true},
		)
	}
	for _, optional := range []releaseCaseArtifact{
		{role: "workload_access_preflight", ref: record.WorkloadAccessPreflight, unique: true},
		{role: "workload_convergence", ref: record.WorkloadConvergence, unique: true},
		{role: "workload_restart", ref: record.WorkloadRestart, unique: true},
		{role: "cronjob_suspension", ref: record.CronJobSuspension, unique: true},
		{role: "node_drain", ref: record.NodeDrain, unique: true},
		{role: "node_scheduling", ref: record.NodeScheduling, unique: true},
		{role: "receipt_loss_witness_signature", ref: record.ReceiptLossWitnessSignature, unique: true},
	} {
		if optional.ref != nil {
			files = append(files, optional)
		}
	}
	return files
}

func distinctReleaseCaseArtifacts(records []operationEvidenceRecord) bool {
	type artifactUse struct {
		role, digest string
	}
	paths := make(map[string]artifactUse, len(records)*3)
	digests := make(map[string]string, len(records)*3)
	for i := range records {
		for _, file := range releaseCaseArtifacts(&records[i]) {
			path, digest := file.ref.Path, file.ref.SHA256
			use := artifactUse{file.role, digest}
			if prior, exists := paths[path]; exists && (prior != use || file.unique) {
				return false
			}
			if prior, exists := digests[digest]; exists && (prior != file.role || file.unique) {
				return false
			}
			paths[path], digests[digest] = use, file.role
		}
	}
	return true
}

func (a releaseArtifact) valid() bool {
	return validReleaseArtifactPath(a.Path) && validReleaseHex(a.SHA256, sha256.Size)
}

func validReleaseArtifactPath(path string) bool {
	return len(path) <= 512 && path != "." && fs.ValidPath(path) && !strings.Contains(path, "\\") &&
		strings.IndexFunc(path, unicode.IsControl) < 0
}

type releaseArchive struct {
	root    *os.Root
	digests map[string]string
}

func (a releaseArchive) verify(artifact releaseArtifact) bool {
	return a.digest(artifact.Path) == artifact.SHA256
}

func (a releaseArchive) digest(path string) string {
	digest, found := a.digests[path]
	if !found {
		digest = a.hashFile(path)
		a.digests[path] = digest
	}
	return digest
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
