package delivery

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var errNativeReclaim = errors.New("cannot verify the approved native LNMP reclamation")

type nativeReclaimDirectory struct {
	Path     string    `json:"path"`
	Children [3]string `json:"children"`
}

func (g *Gateway) nativeReclaimDirectory(site NativeLNMPProfile) (nativeReclaimDirectory, error) {
	cfg := g.profile.Retirement
	root := cfg.ReclaimDirectory
	tree := nativeReclaimDirectory{Path: root}
	if root == "" {
		return tree, nil
	}
	for i, path := range []string{site.Config, site.Content, site.MySQLData} {
		if filepath.Dir(path) != root {
			return tree, errNativeReclaim
		}
		tree.Children[i] = filepath.Base(path)
	}
	if !tree.valid() {
		return tree, errNativeReclaim
	}
	excluded := []string{cfg.Repository, cfg.NativeLNMP.Bundle, cfg.NativeLNMP.Profile, site.Password, site.Nginx.Path,
		site.PHP.Path, site.MySQL.Path, g.profile.AdminSocket, lnmpSystemUnitDirectory}
	if site.PHPINI != nil {
		excluded = append(excluded, site.PHPINI.Path)
	}
	if site.StructuredAccessLog {
		excluded = append(excluded, site.accessLogDirectory())
	}
	for _, kept := range g.sites {
		if kept.native != nil {
			p := kept.native.site
			excluded = append(excluded, p.Content, p.Config, p.MySQLData, p.Password, kept.native.bundle.Bundle)
			if p.StructuredAccessLog {
				excluded = append(excluded, p.accessLogDirectory())
			}
		}
	}
	for _, path := range excluded {
		if !disjointSnapshotLocations(root, path) {
			return tree, errNativeReclaim
		}
	}
	return tree, nil
}

func (d nativeReclaimDirectory) valid() bool {
	return d.Path != "/" && validUnitPath(d.Path) &&
		namePattern.MatchString(d.Children[0]) && namePattern.MatchString(d.Children[1]) && namePattern.MatchString(d.Children[2]) &&
		d.Children[0] != d.Children[1] && d.Children[0] != d.Children[2] && d.Children[1] != d.Children[2]
}

func (d nativeReclaimDirectory) identity(parent *os.Root, name string) (string, string, error) {
	id, err := nativeReclaimDirectoryID(parent, name)
	if err != nil {
		return "", "", err
	}
	if err := checkNativeReclaimMounts(filepath.Join(parent.Name(), name)); err != nil {
		return "", "", err
	}
	entries, err := fs.ReadDir(parent.FS(), name)
	if err != nil || len(entries) != len(d.Children) {
		return "", "", errors.Join(errNativeReclaim, err)
	}
	for _, entry := range entries {
		if !slices.Contains(d.Children[:], entry.Name()) || !entry.IsDir() {
			return "", "", errNativeReclaim
		}
	}
	ids := []string{"native-lnmp-reclaim-tree-v1", d.Path, id}
	for _, child := range d.Children {
		childInfo, err := parent.Lstat(filepath.Join(name, child))
		if err != nil || !childInfo.IsDir() || childInfo.Mode().Perm()&0022 != 0 {
			return "", "", errors.Join(errNativeReclaim, err)
		}
		childID, _ := workspaceRangeStat(childInfo)
		if childID == "" {
			return "", "", errNativeReclaim
		}
		ids = append(ids, child, childID)
	}
	return id, sum([]byte(strings.Join(ids, "\x00"))), nil
}

func nativeReclaimDirectoryID(parent *os.Root, name string) (string, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return "", err
	}
	id, _ := workspaceRangeStat(info)
	if id == "" || !info.IsDir() || !lnmpRootOwned(info) || info.Mode().Perm()&0022 != 0 {
		return "", errNativeReclaim
	}
	return id, nil
}

func verifyNativeReclaimOwnedPath(path string) error {
	value, err := filepath.EvalSymlinks(path)
	if err != nil || value != path || !safeAbsolute(path) {
		return errors.Join(errNativeReclaim, err)
	}
	for ancestor := path; ; ancestor = filepath.Dir(ancestor) {
		info, err := os.Lstat(ancestor)
		if err != nil || !info.IsDir() || !lnmpRootOwned(info) || info.Mode().Perm()&0022 != 0 {
			return errors.Join(errNativeReclaim, err)
		}
		if filepath.Dir(ancestor) == ancestor {
			return nil
		}
	}
}

func (d nativeReclaimDirectory) openParent() (*os.Root, error) {
	parent := filepath.Dir(d.Path)
	if err := verifyNativeReclaimOwnedPath(parent); err != nil {
		return nil, err
	}
	return os.OpenRoot(parent)
}

func (g *Gateway) nativeReclaimTreeSHA(site NativeLNMPProfile) (_ string, retErr error) {
	tree, err := g.nativeReclaimDirectory(site)
	if err != nil || tree.Path == "" {
		return "", err
	}
	if err := verifyNativeReclaimOwnedPath(filepath.Dir(g.profile.AdminSocket)); err != nil {
		return "", err
	}
	parent, err := tree.openParent()
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	_, sha, err := tree.identity(parent, filepath.Base(tree.Path))
	return sha, err
}

func checkNativeReclaimMounts(path string) (retErr error) {
	file, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	decode := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	lines := bufio.NewScanner(file)
	seen := false
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) < 10 {
			return errNativeReclaim
		}
		seen = true
		mount := decode.Replace(fields[4])
		if mount == path || strings.HasPrefix(mount, path+"/") {
			return errWorkspaceMountBoundary
		}
	}
	if !seen {
		return errors.Join(errNativeReclaim, lines.Err())
	}
	return lines.Err()
}

func nativeReclaimContents(ctx context.Context, parent *os.Root, name string) (_ string, retErr error) {
	if err := checkNativeReclaimMounts(filepath.Join(parent.Name(), name)); err != nil {
		return "", err
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, dir.Close()) }()
	digest := sha256.New()
	err = fs.WalkDir(dir.FS(), ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || path == "." {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := dir.Lstat(path)
		if err != nil || info.Mode().Type() != entry.Type() {
			return errors.Join(errNativeReclaim, err)
		}
		id, changed := workspaceRangeStat(info)
		if id == "" || changed == "" {
			return errNativeReclaim
		}
		_, err = fmt.Fprintf(digest, "%s\x00%s\x00%s\x00%d\x00%d\x00", path, id, changed, info.Mode(), info.Size())
		return err
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
