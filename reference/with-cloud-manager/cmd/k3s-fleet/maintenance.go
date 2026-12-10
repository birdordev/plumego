package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"path/filepath"

	"with-cloud-manager/app/fleet"
)

type maintenanceFlags struct {
	bootID         *string
	probeNamespace *string
	probeName      *string
	probeKey       *string
	probeHash      *string
	shutdown       *string
	nodeUID        *string
	backup         *string
	escrow         *string
	changeApproval *string
	drain          *string
	version        *string
	binarySHA      *string
	recoveryIP     *string
	recoveryID     *string
}

func maintenanceOptions(f *flag.FlagSet) maintenanceFlags {
	return maintenanceFlags{
		bootID:         f.String("boot-id", "", "current Linux boot identity captured before maintenance"),
		probeNamespace: f.String("probe-namespace", "", "approved restored ConfigMap namespace"),
		probeName:      f.String("probe-name", "", "approved restored ConfigMap name"),
		probeKey:       f.String("probe-key", "", "approved restored ConfigMap text data key"),
		probeHash:      f.String("probe-sha256", "", "expected SHA-256 of restored value"),

		shutdown:       f.String("shutdown-operation", "", "successful approved hardware shutdown operation"),
		nodeUID:        f.String("node-uid", "", "old kubernetes node UID"),
		backup:         f.String("backup-dir", "", "absolute snapshot bundle directory"),
		escrow:         f.String("escrow-token-out", "", "absolute token escrow path, separate from backup"),
		changeApproval: f.String("approve-change", "", "approved upgrade or restore digest"),
		drain:          f.String("drain-operation", "", "successful approved node drain operation"),
		version:        f.String("target-version", "", "approved full k3s version"),
		binarySHA:      f.String("binary-sha256", "", "approved binary SHA-256"),
		recoveryIP:     f.String("recovery-address", "", "SSH IPv4 of isolated restoration host"),
		recoveryID:     f.String("recovery-system-id", "", "approved DMI UUID of isolated restoration host"),
	}
}

func (f maintenanceFlags) run(ctx context.Context, command string, s fleet.Station, out *json.Encoder,
	hash, approval, selection, binary, token string) error {
	if command == "backup" {
		if approval != hash {
			return errors.New("approved fleet digest mismatch")
		}
		nodes, err := s.Plan.Select([]string{selection}, 1)
		if err != nil {
			return err
		}
		if *f.escrow != "" {
			if err := checkEscrowPaths(*f.backup, *f.escrow); err != nil {
				return err
			}
		}
		b, err := s.Backup(ctx, nodes[0], *f.backup)
		if err != nil {
			return err
		}
		if *f.escrow != "" {
			if err := s.EscrowServerToken(ctx, nodes[0], *f.escrow); err != nil {
				return errors.Join(out.Encode(b), fmt.Errorf("snapshot saved; separate server token escrow failed: %w", err))
			}
		}
		return out.Encode(b)
	}
	b, snapshot, err := fleet.ReadBackup(s.Plan, *f.backup)
	if err != nil {
		return err
	}
	defer func() { _ = snapshot.Close() }()
	target := fleet.Release{Version: *f.version, SHA256: *f.binarySHA}
	switch command {
	case "reboot-plan", "reboot":
		r := fleet.Reboot{PlanSHA: hash, SnapshotSHA: b.SHA256, Node: selection, NodeUID: *f.nodeUID, Drain: *f.drain, BootID: *f.bootID}
		if err := r.Validate(s.Plan, b); err != nil {
			return err
		}
		if command == "reboot-plan" {
			return encodeChange(out, r.Digest(), r)
		}
		if r.Digest() != *f.changeApproval {
			return errors.New("approved reboot digest mismatch")
		}
		cloud, err := configuredCloud(s.Plan)
		if err != nil {
			return err
		}
		result, err := s.Reboot(ctx, cloud, r, b)
		return errors.Join(out.Encode(result), err)

	case "retire-plan", "retire":
		r := fleet.Retirement{PlanSHA: hash, Node: selection, NodeUID: *f.nodeUID, Drain: *f.drain,
			Shutdown: *f.shutdown, SnapshotSHA: b.SHA256}
		if err := r.Validate(s.Plan, b); err != nil {
			return err
		}
		if command == "retire-plan" {
			return encodeChange(out, r.Digest(), r)
		}
		if r.Digest() != *f.changeApproval {
			return errors.New("approved node retirement digest mismatch")
		}
		cloud, err := configuredCloud(s.Plan)
		if err != nil {
			return err
		}
		result, err := s.Retire(ctx, cloud, r, b)
		return errors.Join(out.Encode(result), err)

	case "upgrade-plan", "upgrade":
		u := fleet.Upgrade{PlanSHA256: hash, SnapshotSHA256: b.SHA256, Node: selection, Drain: *f.drain,
			From: fleet.Release{Version: s.Plan.Version, SHA256: s.Plan.BinarySHA256}, Target: target}
		if err := u.Validate(s.Plan); err != nil {
			return err
		}
		if command == "upgrade-plan" {
			return encodeChange(out, u.Digest(), u)
		}
		if u.Digest() != *f.changeApproval {
			return errors.New("approved upgrade digest mismatch")
		}
		cloud, err := configuredCloud(s.Plan)
		if err != nil {
			return err
		}
		result, err := s.Upgrade(ctx, cloud, u, b, binary)
		return errors.Join(out.Encode(result), err)
	case "restore-plan", "restore":
		if target.Version == "" {
			target.Version = b.Version
		}
		r := fleet.Recovery{PlanSHA256: hash, SnapshotSHA256: b.SHA256, Address: *f.recoveryIP, SystemID: *f.recoveryID, Binary: target}
		if *f.probeNamespace != "" || *f.probeName != "" || *f.probeKey != "" || *f.probeHash != "" {
			r.Probe = &fleet.RecoveryProbe{Namespace: *f.probeNamespace, Name: *f.probeName, Key: *f.probeKey, SHA256: *f.probeHash}
		}
		if err := r.Validate(s.Plan, b); err != nil {
			return err
		}
		if command == "restore-plan" {
			return encodeChange(out, r.Digest(), r)
		}
		if r.Digest() != *f.changeApproval {
			return errors.New("approved isolation and recovery digest mismatch")
		}
		result, err := s.Recover(ctx, r, b, snapshot, binary, token)
		return errors.Join(out.Encode(result), err)
	}
	return errors.New("unknown maintenance command")
}

func encodeChange(w *json.Encoder, digest string, change any) error {
	return w.Encode(struct {
		Digest string `json:"sha256"`
		Change any    `json:"change"`
	}{digest, change})
}

func checkEscrowPaths(backup, token string) error {
	if !filepath.IsAbs(backup) || !filepath.IsAbs(token) {
		return errors.New("absolute backup and escrow paths required")
	}
	bundleRoot, err := filepath.EvalSymlinks(filepath.Dir(backup))
	if err != nil {
		return err
	}
	escrowRoot, err := filepath.EvalSymlinks(filepath.Dir(token))
	if err != nil {
		return err
	}
	if escrowRoot == bundleRoot || escrowRoot == filepath.Join(bundleRoot, filepath.Base(backup)) {
		return errors.New("store the token in a separate protected location")
	}
	return nil
}
