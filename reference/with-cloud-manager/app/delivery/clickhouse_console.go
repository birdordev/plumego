package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

const (
	ClickHouseArchiveRecovery = "backup"
	ClickHouseKeeperRecovery  = "keeper"
)

var errClickHouseConsole = errors.New("ClickHouse recovery enrollment changed")

type ClickHouseRecoveryTarget struct {
	Mode        string `json:"mode"`
	Name        string `json:"name"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Generation  string `json:"generation"`
}

func (t ClickHouseRecoveryTarget) ConsoleKey() string {
	return sum([]byte(strings.Join([]string{"clickhouse-recovery-target-v1", t.Mode, t.Name, t.Destination}, "\x00")))
}

func (t ClickHouseRecoveryTarget) Valid() bool {
	return (t.Mode == ClickHouseArchiveRecovery || t.Mode == ClickHouseKeeperRecovery && t.Source == t.Destination) &&
		namePattern.MatchString(t.Name) && validClickHouseRestoreName(t.Source) &&
		validClickHouseRestoreName(t.Destination) && hexDigestPattern.MatchString(t.Generation)
}

func clickHouseCatalogGeneration(profile any) (string, error) {
	raw, err := json.Marshal(profile)
	if err != nil {
		return "", err
	}
	return sum(append([]byte("clickhouse-recovery-catalog-v1\x00"), raw...)), nil
}

func (p ClickHouseRestoreApproval) ConsoleTarget() ClickHouseRecoveryTarget {
	return ClickHouseRecoveryTarget{Mode: ClickHouseArchiveRecovery, Name: p.Name, Source: p.Source,
		Destination: p.Destination, Generation: p.CatalogGeneration}
}

func (p KeeperApproval) ConsoleTarget() ClickHouseRecoveryTarget {
	object := p.Database + "." + p.Table
	return ClickHouseRecoveryTarget{Mode: ClickHouseKeeperRecovery, Name: p.Name, Source: object,
		Destination: object, Generation: p.CatalogGeneration}
}

func (p ClickHouseRestoreProfile) consoleTarget() (ClickHouseRecoveryTarget, error) {
	p.ConsoleRecovery = false
	generation, err := clickHouseCatalogGeneration(p)
	return ClickHouseRecoveryTarget{Mode: ClickHouseArchiveRecovery, Name: p.Name, Source: p.sourceObject().object(),
		Destination: p.destinationObject().object(), Generation: generation}, err
}

func (p KeeperApprovalProfile) consoleTarget() (ClickHouseRecoveryTarget, error) {
	p.ConsoleRecovery = false
	generation, err := clickHouseCatalogGeneration(p)
	object := p.Topology.Database + "." + p.Topology.Table
	return ClickHouseRecoveryTarget{Mode: ClickHouseKeeperRecovery, Name: p.Topology.Name, Source: object,
		Destination: object, Generation: generation}, err
}

func DescribeClickHouseRestore(file string) (*ClickHouseRecoveryTarget, error) {
	profile, err := loadClickHouseRestore(file, true)
	if err != nil || !profile.ConsoleRecovery {
		return nil, err
	}
	target, err := profile.consoleTarget()
	if err != nil || !target.Valid() {
		return nil, errors.Join(errClickHouseConsole, err)
	}
	return &target, nil
}

func DescribeClickHouseKeeper(file string) (*ClickHouseRecoveryTarget, error) {
	profile, err := loadKeeperApproval(file)
	if err != nil || !profile.ConsoleRecovery {
		return nil, err
	}
	target, err := profile.consoleTarget()
	if err != nil || !target.Valid() {
		return nil, errors.Join(errClickHouseConsole, err)
	}
	return &target, nil
}

func PrepareConsoleClickHouseRestore(ctx context.Context, file string) (ClickHouseRestoreApproval, error) {
	profile, err := loadClickHouseRestore(file, true)
	if err != nil || !profile.ConsoleRecovery {
		return ClickHouseRestoreApproval{}, errors.Join(errClickHouseConsole, err)
	}
	target, err := profile.consoleTarget()
	if err != nil {
		return ClickHouseRestoreApproval{}, err
	}
	return bindClickHouseConsolePlan(ctx, file, target, DescribeClickHouseRestore, func() (ClickHouseRestoreApproval, error) {
		plan, err := profile.prepare(ctx, true)
		plan.CatalogGeneration = target.Generation
		return plan, err
	})
}

func PrepareConsoleClickHouseKeeper(ctx context.Context, file string) (KeeperApproval, error) {
	profile, err := loadKeeperApproval(file)
	if err != nil || !profile.ConsoleRecovery {
		return KeeperApproval{}, errors.Join(errClickHouseConsole, err)
	}
	target, err := profile.consoleTarget()
	if err != nil {
		return KeeperApproval{}, err
	}
	return bindClickHouseConsolePlan(ctx, file, target, DescribeClickHouseKeeper, func() (KeeperApproval, error) {
		plan, err := profile.prepare(ctx)
		plan.CatalogGeneration = target.Generation
		return plan, err
	})
}

func bindClickHouseConsolePlan[T any](ctx context.Context, file string, target ClickHouseRecoveryTarget,
	describe func(string) (*ClickHouseRecoveryTarget, error), prepare func() (T, error)) (T, error) {
	plan, err := prepare()
	if err != nil {
		return plan, err
	}
	if err := ctx.Err(); err != nil {
		return plan, err
	}
	return plan, checkClickHouseEnrollment(file, target, describe)
}

func checkClickHouseEnrollment(file string, expected ClickHouseRecoveryTarget, describe func(string) (*ClickHouseRecoveryTarget, error)) error {
	current, err := describe(file)
	if err != nil || current == nil || *current != expected {
		return errors.Join(errClickHouseConsole, err)
	}
	return nil
}

func guardClickHouseConsoleWrite(authorize func(context.Context) error, file string, expected ClickHouseRecoveryTarget,
	describe func(string) (*ClickHouseRecoveryTarget, error)) func(context.Context) error {
	return func(ctx context.Context) error {
		if err := authorize(ctx); err != nil {
			return err
		}
		return checkClickHouseEnrollment(file, expected, describe)
	}
}

func (p ClickHouseRestoreProfile) verifyShardArtifact(ctx context.Context, t clickHouseRestoreTarget) (retErr error) {
	s := t.shard
	if s.Mode == "incremental" {
		source := p.shardChain(t)
		_, _, err := source.unpackChain(ctx, s.BackupID, s.ManifestSHA256, "")
		return err
	}
	meta, file, err := openSnapshot(s.Repository, s.BackupID)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if meta != t.meta {
		return errClickHouseRestore
	}
	return verifySnapshot(ctx, file, meta)
}
