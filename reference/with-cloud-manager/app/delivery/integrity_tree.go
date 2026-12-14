package delivery

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxIntegrityTrees         = 16
	maxIntegrityTreeEntries   = 1024
	maxIntegrityTreeBytes     = 512 << 20
	maxIntegrityBaselineBytes = 2 << 20
)

var errIntegrityTree = errors.New("cannot verify site integrity directory")
var errIntegrityTreeMissing = errors.New("site integrity directory is missing")

type integrityTree struct {
	Path    string               `json:"path"`
	Entries []integrityTreeEntry `json:"entries"`
}

type integrityTreeEntry struct {
	IntegrityEntry
	Directory bool `json:"directory,omitempty"`
}

type integrityTreeBudget struct {
	entries int
	bytes   int64
}

func newIntegrityTreeBudget() integrityTreeBudget {
	return integrityTreeBudget{entries: maxIntegrityTreeEntries, bytes: maxIntegrityTreeBytes}
}

func validIntegrityTreePath(path string) bool {
	return fs.ValidPath(path) && path != "." && len(path) <= 512 && strings.Count(path, "/") < 32 &&
		utf8.ValidString(path) && !strings.ContainsRune(path, '\\') && !strings.ContainsFunc(path, unicode.IsControl)
}

func validateIntegrityScopes(paths, directories []string) error {
	for index, name := range directories {
		if !validIntegrityTreePath(name) || slices.ContainsFunc(directories[:index], func(other string) bool {
			return name == other || strings.HasPrefix(name, other+"/")
		}) || slices.ContainsFunc(paths, func(file string) bool {
			return name == file || strings.HasPrefix(name, file+"/") || strings.HasPrefix(file, name+"/")
		}) {
			return errors.New("invalid or overlapping integrity directory scope")
		}
	}
	return nil
}

type integrityTreeFileReader func(context.Context, string, *os.File, os.FileInfo) (int64, string, error)

func readIntegrityTree(ctx context.Context, root *os.Root, name string, budget *integrityTreeBudget) (integrityTree, error) {
	return readIntegrityTreeWith(ctx, root, name, budget, hashIntegrityTreeFile)
}

func readIntegrityTreeWith(ctx context.Context, root *os.Root, name string, budget *integrityTreeBudget,
	read integrityTreeFileReader,
) (_ integrityTree, retErr error) {
	tree := integrityTree{Path: name}
	before, err := root.Lstat(filepath.FromSlash(name))
	if errors.Is(err, os.ErrNotExist) {
		return tree, errIntegrityTreeMissing
	}
	if err != nil {
		return tree, err
	}
	parent, err := openFileDestination(root, name)
	if err != nil {
		return tree, err
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	anchor, err := root.Open(".")
	if err != nil {
		return tree, err
	}
	mount, err := detectWorkspaceMount(anchor)
	if err := errors.Join(err, anchor.Close()); err != nil {
		return tree, err
	}
	if !before.IsDir() || before.Mode().Perm()&0022 != 0 {
		return tree, errIntegrityTree
	}
	if err := tree.inspect(ctx, parent, filepath.Base(name), name, before, mount, budget, read); err != nil {
		return tree, err
	}
	after, err := root.Lstat(filepath.FromSlash(name))
	if err != nil || !sameIntegrityNode(before, after) {
		return tree, errors.Join(errIntegrityTree, err)
	}
	slices.SortFunc(tree.Entries, func(a, b integrityTreeEntry) int { return cmp.Compare(a.Path, b.Path) })
	return tree, nil
}

func (tree *integrityTree) inspect(ctx context.Context, root *os.Root, name, display string, before os.FileInfo,
	mount workspaceBoundary, budget *integrityTreeBudget, read integrityTreeFileReader) (retErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validIntegrityTreePath(display) || budget.entries == 0 || !before.IsDir() && !before.Mode().IsRegular() {
		return errIntegrityTree
	}
	budget.entries--
	file, err := openWorkspaceReadOnly(root, name)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	actual, err := file.Stat()
	if err != nil || !sameIntegrityNode(before, actual) {
		return errors.Join(errIntegrityTree, err)
	}
	if err := mount.check(file); err != nil {
		return err
	}
	entry := integrityTreeEntry{IntegrityEntry: IntegrityEntry{Path: display, Mode: before.Mode().Perm()},
		Directory: before.IsDir()}
	if entry.Directory {
		if before.Mode().Perm()&0022 != 0 {
			return errIntegrityTree
		}
		if err := tree.inspectChildren(ctx, root, file, name, display, mount, budget, read); err != nil {
			return err
		}
	} else {
		if before.Size() < 0 || before.Size() > maxIntegrityBytes || before.Size() > budget.bytes {
			return errIntegrityTree
		}
		budget.bytes -= before.Size()
		num, digest, err := read(ctx, display, file, before)
		if err != nil {
			return err
		}
		entry.Bytes, entry.SHA256 = num, digest
	}
	after, err := root.Lstat(name)
	if err != nil || !sameIntegrityNode(before, after) {
		return errors.Join(errIntegrityTree, err)
	}
	tree.Entries = append(tree.Entries, entry)
	return nil
}

func (tree *integrityTree) inspectChildren(ctx context.Context, root *os.Root, file *os.File, name, display string,
	mount workspaceBoundary, budget *integrityTreeBudget, read integrityTreeFileReader) error {
	for {
		children, err := file.ReadDir(32)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		for _, child := range children {
			path := filepath.Join(name, child.Name())
			info, err := root.Lstat(path)
			if err != nil {
				return err
			}
			if err := tree.inspect(ctx, root, path, display+"/"+child.Name(), info, mount, budget, read); err != nil {
				return err
			}
		}
	}
}

func hashIntegrityTreeFile(ctx context.Context, _ string, file *os.File, before os.FileInfo) (int64, string, error) {
	hash := sha256.New()
	stream := &snapshotWriter{ctx: ctx, dst: hash}
	num, err := io.Copy(stream, io.LimitReader(file, before.Size()+1))
	if err != nil || num != before.Size() {
		return 0, "", errors.Join(errIntegrityTree, err)
	}
	return num, hex.EncodeToString(hash.Sum(nil)), nil
}

func sameIntegrityNode(before, after os.FileInfo) bool {
	return os.SameFile(before, after) && before.Mode() == after.Mode() && before.Size() == after.Size() &&
		before.ModTime().Equal(after.ModTime())
}

func checkIntegrityTrees(ctx context.Context, root *os.Root, directories []string, trees []integrityTree) ([]IntegrityDifference, error) {
	if len(directories) != len(trees) {
		return nil, errors.New("invalid site integrity directory baseline")
	}
	var differences []IntegrityDifference
	budget := newIntegrityTreeBudget()
	for index, name := range directories {
		prior := trees[index]
		if !prior.valid(name) {
			return nil, errors.New("invalid site integrity directory baseline")
		}
		current, err := readIntegrityTree(ctx, root, name, &budget)
		switch {
		case ctx.Err() != nil:
			return differences, ctx.Err()
		case errors.Is(err, errIntegrityTreeMissing):
			differences = append(differences, IntegrityDifference{Path: name, State: "missing"})
		case err != nil:
			differences = append(differences, IntegrityDifference{Path: name, State: "unverified"})
		default:
			differences = append(differences, compareIntegrityTreeEntries(prior.Entries, current.Entries)...)
		}
	}
	return differences, nil
}

func (tree integrityTree) valid(name string) bool {
	if tree.Path != name || len(tree.Entries) == 0 || len(tree.Entries) > maxIntegrityTreeEntries ||
		tree.Entries[0].Path != name || !tree.Entries[0].Directory {
		return false
	}
	for index, entry := range tree.Entries {
		if !validIntegrityTreePath(entry.Path) || entry.Mode & ^os.ModePerm != 0 ||
			(index > 0 && (!strings.HasPrefix(entry.Path, name+"/") || tree.Entries[index-1].Path >= entry.Path)) {
			return false
		}
		if entry.Directory {
			if entry.Bytes != 0 || entry.SHA256 != "" {
				return false
			}
		} else if entry.Bytes < 0 || entry.Bytes > maxIntegrityBytes || !hexDigestPattern.MatchString(entry.SHA256) {
			return false
		}
	}
	return true
}

func compareIntegrityTreeEntries(prior, current []integrityTreeEntry) []IntegrityDifference {
	before := make(map[string]integrityTreeEntry, len(prior))
	for _, entry := range prior {
		before[entry.Path] = entry
	}
	var differences []IntegrityDifference
	for _, entry := range current {
		previous, exists := before[entry.Path]
		delete(before, entry.Path)
		switch {
		case !exists:
			differences = append(differences, IntegrityDifference{Path: entry.Path, State: "added"})
		case entry != previous:
			differences = append(differences, IntegrityDifference{Path: entry.Path, State: "changed"})
		}
	}
	for path := range before {
		differences = append(differences, IntegrityDifference{Path: path, State: "missing"})
	}
	slices.SortFunc(differences, func(a, b IntegrityDifference) int { return cmp.Compare(a.Path, b.Path) })
	return differences
}
