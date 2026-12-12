package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"
)

const (
	PostgresPITREngine = "postgresql"
	MySQLPITREngine    = "mysql"
)

var errPITRConsoleProfile = errors.New("database recovery enrollment changed")

type PITRConsoleTarget struct {
	RecoveryPoint *time.Time `json:"recovery_point,omitempty"`
	Engine        string     `json:"engine"`
	Name          string     `json:"name"`
	Database      string     `json:"database"`
	Target        string     `json:"target"`
	Generation    string     `json:"generation"`
}

func (t PITRConsoleTarget) ConsoleKey() string {
	return sum([]byte(strings.Join([]string{"site-pitr-target-v1", t.Engine, t.Name, t.Target}, "\x00")))
}

func (t PITRConsoleTarget) Valid() bool {
	if !namePattern.MatchString(t.Name) || !namePattern.MatchString(t.Target) || !hexDigestPattern.MatchString(t.Generation) {
		return false
	}
	switch t.Engine {
	case PostgresPITREngine:
		return sqlNamePattern.MatchString(t.Database) && t.RecoveryPoint != nil && !t.RecoveryPoint.IsZero() &&
			t.RecoveryPoint.Location() == time.UTC && t.RecoveryPoint.Truncate(time.Microsecond).Equal(*t.RecoveryPoint)
	case MySQLPITREngine:
		return validMySQLPITRDatabase(t.Database) && t.RecoveryPoint == nil
	default:
		return false
	}
}

func (t PITRConsoleTarget) Matches(other PITRConsoleTarget) bool {
	if t.RecoveryPoint != nil && other.RecoveryPoint != nil {
		if !t.RecoveryPoint.Equal(*other.RecoveryPoint) {
			return false
		}
		t.RecoveryPoint, other.RecoveryPoint = nil, nil
	}
	return t == other
}

func pitrProfileBinding(profile any) (string, error) {
	raw, err := json.Marshal(profile)
	if err != nil {
		return "", err
	}
	return sum(raw), nil
}

func pitrCatalogGeneration(binding string) string {
	return sum([]byte("site-pitr-catalog-v1\x00" + binding))
}

func validPITRCatalogGeneration(binding, generation string) bool {
	return generation == "" || pitrCatalogGeneration(binding) == generation
}

func (p PostgresPITRApproval) ConsoleTarget() PITRConsoleTarget {
	return PITRConsoleTarget{Engine: PostgresPITREngine, Name: p.Name, Database: p.Database, Target: p.Target,
		Generation: p.CatalogGeneration, RecoveryPoint: &p.RecoverUntil}
}

func (p MySQLPITRApproval) ConsoleTarget() PITRConsoleTarget {
	return PITRConsoleTarget{Engine: MySQLPITREngine, Name: p.Name, Database: p.Database, Target: p.Target, Generation: p.CatalogGeneration}
}

func DescribePostgresPITRTarget(path string) (*PITRConsoleTarget, error) {
	profile, err := readPostgresPITRApproval(path)
	if err != nil || !profile.ConsoleRecovery {
		return nil, err
	}
	binding, err := profile.binding()
	if err != nil {
		return nil, err
	}
	return &PITRConsoleTarget{Engine: PostgresPITREngine, Name: profile.Name, Database: profile.Database,
		Target: filepath.Base(profile.Restore.Destination), Generation: pitrCatalogGeneration(binding), RecoveryPoint: &profile.Restore.RecoverUntil}, nil
}

func DescribeMySQLPITRTarget(path string) (*PITRConsoleTarget, error) {
	profile, err := readMySQLPITRApproval(path)
	if err != nil || !profile.ConsoleRecovery {
		return nil, err
	}
	binding, err := profile.binding()
	if err != nil {
		return nil, err
	}
	return &PITRConsoleTarget{Engine: MySQLPITREngine, Name: profile.Name, Database: profile.Database,
		Target: filepath.Base(profile.Restore.Destination), Generation: pitrCatalogGeneration(binding)}, nil
}

func guardPITRConsoleWrite(authorize func(context.Context) error, path string, expected PITRConsoleTarget,
	describe func(string) (*PITRConsoleTarget, error),
) func(context.Context) error {
	return func(ctx context.Context) error {
		if err := authorize(ctx); err != nil {
			return err
		}
		current, err := describe(path)
		if err != nil || current == nil || !current.Matches(expected) {
			return errors.Join(errPITRConsoleProfile, err)
		}
		return nil
	}
}
