package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

type NativeLNMPReclaimResult struct {
	Site          string `json:"site"`
	RecoveryPoint string `json:"recovery_point"`
	ApprovalSHA   string `json:"approval_sha256"`
	State         string `json:"state"`
}

func RunNativeLNMPReclaimTick(ctx context.Context, repository string) (_ []NativeLNMPReclaimResult, retErr error) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return nil, errors.ErrUnsupported
	}
	if err := verifyNativeReclaimOwnedPath(repository); err != nil {
		return nil, err
	}
	repo, err := openRecoveryRepository(ctx, repository)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	results := make([]NativeLNMPReclaimResult, 0)
	root, err := repo.openNativeReclaims()
	if errors.Is(err, os.ErrNotExist) {
		return results, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	files, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	host, err := ServiceHostIdentity()
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return results, errors.Join(retErr, err)
		}
		id, ok := nativeReclaimPointID(file.Name())
		if !ok {
			continue
		}
		job, err := readNativeReclaimJob(root, id)
		if err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("read reclamation %s: %w", id, err))
			continue
		}
		if job.Host != host {
			continue
		}
		if err := job.reclaim(ctx, repo, root); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("reclaim %s: %w", id, err))
		}
		results = append(results, NativeLNMPReclaimResult{Site: job.Site, RecoveryPoint: id, ApprovalSHA: job.ApprovalSHA, State: job.State})
	}
	return results, retErr
}

func (j *nativeReclaimJob) reclaim(ctx context.Context, repo *snapshotRepository, root *os.Root) (retErr error) {
	if j.State == nativeReclaimComplete || j.State == nativeReclaimCancelled {
		return nil
	}
	hold, err := repo.recoveryProtection(j.RecoveryPoint, j.RecoverySHA)
	if err != nil || hold.Before(j.ProtectUntil) {
		return errors.Join(errNativeReclaim, err)
	}
	if hold.After(time.Now()) {
		return nil
	}
	receipt, err := repo.verifyRecoveryPoint(ctx, j.RecoveryPoint, j.RecoverySHA)
	source := receipt.Point.NativeLNMP
	if err != nil || source == nil || source.HostSHA256 != j.Host || source.Name != j.Site ||
		source.ReleaseSHA256 != j.ReleaseSHA || receipt.Point.SourcePort != j.HTTPPort {
		return errors.Join(errNativeReclaim, err)
	}
	units, lock, err := openLNMPSystemUnits(ctx)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), units.Close()) }()
	if err := j.checkRoutes(ctx); err != nil {
		return err
	}
	parent, err := j.Tree.openParent()
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	active := filepath.Base(j.Tree.Path)
	detached := ".plumego-lnmp-reclaim-" + j.ApprovalSHA
	if j.State == nativeReclaimScheduled {
		if err := j.detach(ctx, parent, units, active, detached, receipt.Point.Database.Manifest.EngineID); err != nil {
			return err
		}
		if err := j.advance(root, nativeReclaimPurging); err != nil {
			return err
		}
	}
	if err := j.purge(ctx, parent, units, active, detached); err != nil {
		return err
	}
	return j.advance(root, nativeReclaimComplete)
}

func (j *nativeReclaimJob) advance(root *os.Root, state string) error {
	next := *j
	next.State = state
	if err := next.write(root, true); err != nil {
		return err
	}
	*j = next
	return nil
}

func (j nativeReclaimJob) detach(ctx context.Context, parent, units *os.Root, active, detached, uuid string) error {
	name := active
	detachedID, err := nativeReclaimDirectoryID(parent, detached)
	if err == nil {
		if detachedID != j.DirectoryID {
			return errNativeReclaim
		}
		if _, err := parent.Lstat(active); !errors.Is(err, os.ErrNotExist) {
			return errors.Join(errNativeReclaim, err)
		}
		name = detached
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	id, sha, err := j.Tree.identity(parent, name)
	if err != nil || id != j.DirectoryID || sha != j.TreeSHA {
		return errors.Join(errNativeReclaim, err)
	}
	dbUUID, err := nativeRetirementMySQLUUID(filepath.Join(parent.Name(), name, j.Tree.Children[2]))
	if err != nil || dbUUID != uuid {
		return errors.Join(errNativeReclaim, err)
	}
	if err := j.checkUnitsStopped(ctx, units, false); err != nil {
		return err
	}
	contents, err := nativeReclaimContents(ctx, parent, name)
	if err != nil || contents != j.ContentsSHA {
		return errors.Join(errors.New("native LNMP site files changed after retirement"), err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if name == active {
		if err := parent.Rename(active, detached); err != nil {
			return err
		}
	}
	return syncWorkspaceFolder(parent)
}

func (j nativeReclaimJob) purge(ctx context.Context, parent, units *os.Root, active, detached string) error {
	id, err := nativeReclaimDirectoryID(parent, detached)
	if err != nil && !errors.Is(err, os.ErrNotExist) || err == nil && id != j.DirectoryID {
		return errors.Join(errNativeReclaim, err)
	}
	if _, err := parent.Lstat(active); !errors.Is(err, os.ErrNotExist) {
		return errors.Join(errNativeReclaim, err)
	}
	if err := j.checkRoutes(ctx); err != nil {
		return err
	}
	if id != "" {
		if err := checkNativeReclaimMounts(filepath.Join(parent.Name(), detached)); err != nil {
			return err
		}
	}
	if err := j.removeUnits(ctx, units); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if id != "" {
		current, err := nativeReclaimDirectoryID(parent, detached)
		if err != nil || current != j.DirectoryID {
			return errors.Join(errNativeReclaim, err)
		}
		if err := checkNativeReclaimMounts(filepath.Join(parent.Name(), detached)); err != nil {
			return err
		}
		if err := parent.RemoveAll(detached); err != nil {
			return err
		}
	}
	return syncWorkspaceFolder(parent)
}

func (j nativeReclaimJob) checkRoutes(ctx context.Context) error {
	if err := verifyNativeReclaimOwnedPath(filepath.Dir(j.AdminSocket)); err != nil {
		return err
	}
	socket, err := os.Lstat(j.AdminSocket)
	if err != nil || socket.Mode()&os.ModeSocket == 0 || socket.Mode().Perm()&0007 != 0 {
		return errors.Join(errNativeReclaim, err)
	}
	g := Gateway{profile: GatewayProfile{Name: j.Gateway}, client: protectedCaddyClient(j.AdminSocket, socket)}
	data, _, err := g.current(ctx)
	if err != nil {
		return err
	}
	var routes []gatewayRoute
	if err := json.Unmarshal(data, &routes); err != nil {
		return err
	}
	for _, route := range routes {
		host := route.host()
		port, valid := managedReclaimRoutePort(route)
		if !valid || !validDomain(host) || route.ID != g.routePrefix()+host ||
			port == j.HTTPPort || slices.Contains(j.Domains, host) {
			return errors.New("native LNMP reclaim requires the retired domains and origin to remain detached")
		}
	}
	return nil
}

func managedReclaimRoutePort(route gatewayRoute) (int, bool) {
	if !route.Terminal || len(route.Handle) != 1 {
		return 0, false
	}
	handle := route.Handle[0]
	upstreams, ok := handle["upstreams"].([]any)
	if !ok || len(handle) != 2 || handle["handler"] != "reverse_proxy" || len(upstreams) != 1 {
		return 0, false
	}
	upstream, ok := upstreams[0].(map[string]any)
	if !ok || len(upstream) != 1 {
		return 0, false
	}
	dial, _ := upstream["dial"].(string)
	raw, ok := strings.CutPrefix(dial, "127.0.0.1:")
	port, err := strconv.Atoi(raw)
	return port, ok && err == nil && port >= 1 && port <= 65535 && raw == strconv.Itoa(port)
}
