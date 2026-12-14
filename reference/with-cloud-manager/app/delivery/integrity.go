package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const maxIntegrityBytes = 128 << 20

var ErrSiteIntegrityDrift = errors.New("site integrity drift detected")

type IntegrityProfile struct {
	Root        string   `json:"root"`
	Baseline    string   `json:"baseline"`
	Paths       []string `json:"paths"`
	Directories []string `json:"directories,omitempty"`
}

type IntegrityEntry struct {
	Path   string      `json:"path"`
	Bytes  int64       `json:"bytes"`
	Mode   os.FileMode `json:"mode"`
	SHA256 string      `json:"sha256"`
}

type IntegrityBaseline struct {
	Scope string           `json:"scope_sha256"`
	At    time.Time        `json:"created_at"`
	Files []IntegrityEntry `json:"files"`
	Trees []integrityTree  `json:"trees,omitempty"`
}

type IntegrityDifference struct {
	Path  string `json:"path"`
	State string `json:"state"`
}

func loadIntegrityProfile(path string) (IntegrityProfile, string, error) {
	var profile IntegrityProfile
	if err := DecodeFile(path, &profile); err != nil {
		return profile, "", err
	}
	if privateDirectory(profile.Root) != nil || !safeAbsolute(profile.Baseline) ||
		privateDirectory(filepath.Dir(profile.Baseline)) != nil || len(profile.Paths)+len(profile.Directories) == 0 ||
		len(profile.Paths) > 128 || len(profile.Directories) > maxIntegrityTrees {
		return profile, "", errSiteFiles
	}
	root, err := filepath.EvalSymlinks(profile.Root)
	if err != nil {
		return profile, "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(profile.Baseline))
	if err != nil || !disjointSnapshotLocations(root, filepath.Join(parent, filepath.Base(profile.Baseline))) {
		return profile, "", errors.New("integrity baseline must be stored outside the inspected root")
	}
	slices.Sort(profile.Paths)
	for index, name := range profile.Paths {
		if !ValidWorkspacePath(name) || index > 0 && profile.Paths[index-1] == name {
			return profile, "", errSiteFiles
		}
	}
	slices.Sort(profile.Directories)
	if err := validateIntegrityScopes(profile.Paths, profile.Directories); err != nil {
		return profile, "", err
	}
	profile.Root = root
	data, err := json.Marshal(profile)
	if err != nil {
		return profile, "", err
	}
	return profile, sum(data), nil
}

func CaptureSiteIntegrity(ctx context.Context, config string) (_ IntegrityBaseline, retErr error) {
	profile, binding, err := loadIntegrityProfile(config)
	if err != nil {
		return IntegrityBaseline{}, err
	}
	root, err := os.OpenRoot(profile.Root)
	if err != nil {
		return IntegrityBaseline{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	baseline := IntegrityBaseline{Scope: binding, At: time.Now().UTC(), Files: make([]IntegrityEntry, 0, len(profile.Paths))}
	for _, name := range profile.Paths {
		entry, err := integrityFile(ctx, root, name)
		if err != nil {
			return IntegrityBaseline{}, err
		}
		baseline.Files = append(baseline.Files, entry)
	}
	budget := newIntegrityTreeBudget()
	for _, name := range profile.Directories {
		tree, err := readIntegrityTree(ctx, root, name, &budget)
		if err != nil {
			return IntegrityBaseline{}, err
		}
		baseline.Trees = append(baseline.Trees, tree)
	}
	raw, err := json.Marshal(baseline)
	if err != nil {
		return IntegrityBaseline{}, err
	}
	dir, err := os.OpenRoot(filepath.Dir(profile.Baseline))
	if err != nil {
		return IntegrityBaseline{}, err
	}
	defer func() { retErr = errors.Join(retErr, dir.Close()) }()
	if err := publishSiteContent(dir, filepath.Base(profile.Baseline), raw); err != nil {
		return IntegrityBaseline{}, err
	}
	return baseline, nil
}

func CheckSiteIntegrity(ctx context.Context, config string) (_ []IntegrityDifference, retErr error) {
	profile, binding, err := loadIntegrityProfile(config)
	if err != nil {
		return nil, err
	}
	var baseline IntegrityBaseline
	raw, err := readPrivate(profile.Baseline, maxIntegrityBaselineBytes)
	if err != nil {
		return nil, err
	}
	if err := decodeSiteJSON(raw, &baseline); err != nil {
		return nil, err
	}
	if baseline.Scope != binding || baseline.At.IsZero() || len(baseline.Files) != len(profile.Paths) {
		return nil, errors.New("integrity baseline scope differs from policy")
	}
	root, err := os.OpenRoot(profile.Root)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	differences := make([]IntegrityDifference, 0)
	for index, prior := range baseline.Files {
		if err := ctx.Err(); err != nil {
			return differences, err
		}
		if prior.Path != profile.Paths[index] || !hexDigestPattern.MatchString(prior.SHA256) {
			return nil, errors.New("invalid site integrity baseline")
		}
		entry, err := integrityFile(ctx, root, prior.Path)
		state := "changed"
		switch {
		case errors.Is(err, os.ErrNotExist):
			state = "missing"
		case err != nil:
			state = "unverified"
		case entry == prior:
			continue
		}
		differences = append(differences, IntegrityDifference{Path: prior.Path, State: state})
	}
	trees, err := checkIntegrityTrees(ctx, root, profile.Directories, baseline.Trees)
	differences = append(differences, trees...)
	if err != nil {
		return differences, err
	}
	if len(differences) > 0 {
		return differences, ErrSiteIntegrityDrift
	}
	return differences, nil
}

func integrityFile(ctx context.Context, root *os.Root, path string) (IntegrityEntry, error) {
	dir, err := openFileDestination(root, path)
	if err != nil {
		return IntegrityEntry{}, err
	}
	defer func() { _ = dir.Close() }()
	name := filepath.Base(path)
	info, err := dir.Lstat(name)
	if err != nil {
		return IntegrityEntry{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxIntegrityBytes {
		return IntegrityEntry{}, errSiteFiles
	}
	file, err := dir.Open(name)
	if err != nil {
		return IntegrityEntry{}, err
	}
	defer func() { _ = file.Close() }()
	current, err := file.Stat()
	if err != nil || !os.SameFile(info, current) || info.Size() != current.Size() {
		return IntegrityEntry{}, errSiteFiles
	}
	hash := sha256.New()
	w := &snapshotWriter{ctx: ctx, dst: hash}
	n, err := io.Copy(w, io.LimitReader(file, info.Size()+1))
	if err != nil || n != info.Size() {
		return IntegrityEntry{}, errSiteFiles
	}
	after, err := dir.Lstat(name)
	if err != nil || !os.SameFile(after, info) || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) || after.Mode() != info.Mode() {
		return IntegrityEntry{}, errSiteFiles
	}
	return IntegrityEntry{Path: path, Bytes: n, Mode: info.Mode().Perm(), SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}
