package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

const nativeLNMPDatabaseEvidenceFile = ".plumego-lnmp-initialization.json"

type NativeLNMPDatabaseEvidence struct {
	Version           int    `json:"format_version"`
	Operation         string `json:"operation_id"`
	PlanSHA256        string `json:"plan_sha256"`
	DirectorySHA256   string `json:"directory_sha256"`
	MySQLServerSHA256 string `json:"mysql_server_sha256"`
}

type lnmpInitializationMarker struct {
	NativeLNMPDatabaseEvidence
	CredentialGeneration string `json:"credential_generation,omitempty"`
}

func (d nativeLNMPDatabase) writeBootstrapEvidence(stage, operation string, plan NativeLNMPDatabasePlan) (NativeLNMPDatabaseEvidence, error) {
	evidence, err := d.bootstrapEvidence(stage, operation, plan.SHA256)
	if err != nil {
		return evidence, err
	}
	raw, err := json.Marshal(lnmpInitializationMarker{evidence, d.credentialGeneration})
	if err != nil {
		return evidence, err
	}
	return evidence, writeBundleFile(filepath.Join(stage, nativeLNMPDatabaseEvidenceFile), raw)
}

func (d nativeLNMPDatabase) bootstrapEvidence(dir, operation, planSHA string) (NativeLNMPDatabaseEvidence, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return NativeLNMPDatabaseEvidence{}, err
	}
	identity := lnmpDirectoryIdentity(info, d.uid)
	if identity == "" {
		return NativeLNMPDatabaseEvidence{}, errLNMPDatabase
	}
	uuid, err := nativeRetirementMySQLUUID(dir)
	if err != nil {
		return NativeLNMPDatabaseEvidence{}, errors.Join(errLNMPDatabase, err)
	}
	return NativeLNMPDatabaseEvidence{Version: 1, Operation: operation, PlanSHA256: planSHA,
		DirectorySHA256: identity, MySQLServerSHA256: sum([]byte("native-lnmp-initialized-mysql-v1\x00" + uuid))}, nil
}

// ObserveNativeLNMPDatabase verifies the published initialization marker and current data identity.
// It does not start MySQL, read data tables or initialize a directory.
func ObserveNativeLNMPDatabase(ctx context.Context, profile, operation, fingerprint string) (_ NativeLNMPDatabaseEvidence, retErr error) {
	if !identifier(operation) || !hexDigestPattern.MatchString(fingerprint) {
		return NativeLNMPDatabaseEvidence{}, errLNMPDatabase
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	d, err := loadNativeLNMPDatabase(ctx, profile)
	if err != nil {
		return NativeLNMPDatabaseEvidence{}, err
	}
	expected, err := d.bootstrapEvidence(d.site.MySQLData, operation, fingerprint)
	if err != nil {
		return NativeLNMPDatabaseEvidence{}, err
	}
	root, err := os.OpenRoot(d.site.MySQLData)
	if err != nil {
		return NativeLNMPDatabaseEvidence{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	base, err := root.Stat(".")
	if err != nil || lnmpDirectoryIdentity(base, d.uid) != expected.DirectorySHA256 {
		return NativeLNMPDatabaseEvidence{}, errors.Join(errLNMPDatabase, err)
	}
	file, err := openWorkspaceReadOnly(root, nativeLNMPDatabaseEvidenceFile)
	if err != nil {
		return NativeLNMPDatabaseEvidence{}, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	before, err := file.Stat()
	const sizeLimit = 2048
	if err != nil || !before.Mode().IsRegular() || before.Mode().Perm()&0077 != 0 || before.Size() > sizeLimit || !lnmpRootOwned(before) {
		return NativeLNMPDatabaseEvidence{}, errors.Join(errLNMPDatabase, err)
	}
	var marker lnmpInitializationMarker
	raw, err := io.ReadAll(io.LimitReader(file, sizeLimit+1))
	if err != nil || int64(len(raw)) != before.Size() {
		return NativeLNMPDatabaseEvidence{}, errors.Join(errLNMPDatabase, err)
	}
	if err := decodeSiteJSON(raw, &marker); err != nil || marker.NativeLNMPDatabaseEvidence != expected ||
		(marker.CredentialGeneration != "" && !hexDigestPattern.MatchString(marker.CredentialGeneration)) {
		return NativeLNMPDatabaseEvidence{}, errors.Join(errLNMPDatabase, err)
	}
	// 仅对账使用发布时的代次。旧回执的空代次还原旧版计划，其余绑定仍按现场重算。
	d.credentialGeneration = marker.CredentialGeneration
	plan, err := d.plan()
	if err != nil || plan.SHA256 != fingerprint {
		return NativeLNMPDatabaseEvidence{}, errors.Join(errLNMPDatabase, err)
	}
	current, err := root.Lstat(nativeLNMPDatabaseEvidenceFile)
	latest, dirErr := os.Lstat(d.site.MySQLData)
	if err != nil || dirErr != nil || !os.SameFile(current, before) || !os.SameFile(base, latest) {
		return NativeLNMPDatabaseEvidence{}, errors.Join(errLNMPDatabase, err, dirErr)
	}
	return expected, ctx.Err()
}
