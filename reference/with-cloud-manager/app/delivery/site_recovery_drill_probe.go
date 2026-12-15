package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const recoverySampleLimit = 1 << 20

func (db siteDatabase) isolatedRecoveryNetwork(ctx context.Context, id string) bool {
	raw, err := db.docker(ctx, "inspect", "--type=container", id).Output()
	var state []struct {
		HostConfig struct {
			NetworkMode     string
			PublishAllPorts bool
			PortBindings    map[string]json.RawMessage
		}
		NetworkSettings struct {
			Networks map[string]struct{ NetworkID string }
		}
	}
	if err != nil || len(raw) > 128<<10 || json.Unmarshal(raw, &state) != nil || len(state) != 1 {
		return false
	}
	host, networks := state[0].HostConfig, state[0].NetworkSettings.Networks
	if host.NetworkMode == "host" || strings.HasPrefix(host.NetworkMode, "container:") || host.PublishAllPorts || len(host.PortBindings) != 0 {
		return false
	}
	for name, network := range networks {
		if name == "none" && host.NetworkMode == "none" {
			continue
		}
		if !db.exclusiveRecoveryBridge(ctx, id, network.NetworkID) {
			return false
		}
	}
	return true
}

func (db siteDatabase) exclusiveRecoveryBridge(ctx context.Context, id, network string) bool {
	if !containerIDPattern.MatchString(network) {
		return false
	}
	raw, err := db.docker(ctx, "network", "inspect", network).Output()
	var state []struct {
		Driver     string
		Internal   bool
		Containers map[string]json.RawMessage
	}
	if err != nil || len(raw) > 128<<10 || json.Unmarshal(raw, &state) != nil || len(state) != 1 ||
		state[0].Driver != "bridge" || !state[0].Internal || len(state[0].Containers) != 1 {
		return false
	}
	_, owns := state[0].Containers[id]
	return owns
}

func (d siteRecoveryDrill) databaseReadback(ctx context.Context) string {
	p := d.profile.DatabaseSample
	query := fmt.Sprintf(`BEGIN READ ONLY; SELECT encode(sha256(convert_to("%s"::text, 'UTF8')), 'hex')
		FROM "public"."%s" WHERE "%s"=%d LIMIT 2; COMMIT;`, p.Column, p.Table, p.KeyColumn, *p.Key)
	if d.point.Database.Manifest.Engine == "mysql" {
		query = fmt.Sprintf("START TRANSACTION READ ONLY; SELECT SHA2(CONVERT(`%s` USING utf8mb4), 256) "+
			"FROM `%s` WHERE `%s`=%d LIMIT 2; COMMIT;", p.Column, p.Table, p.KeyColumn, *p.Key)
	}
	actual := d.query(ctx, query)
	if actual == p.SHA256 {
		return actual
	}
	return ""
}

func (d siteRecoveryDrill) query(ctx context.Context, query string) string {
	if d.point.Database.Manifest.Engine == "mysql" {
		value, err := d.db.mysqlQuery(ctx, d.id, query)
		if err != nil {
			return ""
		}
		return value
	}
	result, err := d.db.psql(ctx, d.id, "--no-align", "--tuples-only", "--command", query).Output()
	if err != nil || len(result) > 8192 {
		return ""
	}
	return strings.TrimSpace(string(result))
}

func (d siteRecoveryDrill) databaseWitness(operation string) string {
	return sum([]byte("site-recovery-database-v1\x00" + operation + "\x00" + d.approval.SHA256 + "\x00" + d.database.SHA256 + "\x00" + d.id))
}

func (d siteRecoveryDrill) databaseRestored(ctx context.Context, operation string, allowLegacy bool) bool {
	query := "SELECT approval_sha256 FROM cloud_manager_delivery.restore_receipt"
	if d.point.Database.Manifest.Engine == "mysql" {
		query = "SELECT checksum FROM " + mysqlReceiptTable
	}
	got := d.query(ctx, query)
	return got == d.databaseWitness(operation) || allowLegacy && got == d.database.SHA256
}

func (d siteRecoveryDrill) fileReadback(ctx context.Context, path string) (_ string, retErr error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	sample := d.profile.FileSample
	parent, err := openFileDestination(root, sample)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	name := filepath.Base(sample)
	file, before, err := openWorkspaceRegularFile(parent, name)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if before.Size() > recoverySampleLimit {
		return "", errRecoveryDrill
	}
	hash := sha256.New()
	written, err := io.Copy(hash, io.LimitReader(workspaceCopyReader{ctx: ctx, source: file}, before.Size()+1))
	after, statErr := parent.Lstat(name)
	revision := workspaceRangeRevision(before)
	if err != nil || ctx.Err() != nil || statErr != nil || !after.Mode().IsRegular() ||
		!os.SameFile(before, after) || written != before.Size() || revision == "" || revision != workspaceRangeRevision(after) {
		return "", errors.Join(errRecoveryDrill, err, ctx.Err(), statErr)
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	if actual == d.profile.FileSHA256 {
		return actual, nil
	}
	return "", errRecoveryDrill
}
