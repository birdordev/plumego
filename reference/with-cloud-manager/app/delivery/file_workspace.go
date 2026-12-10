package delivery

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"
)

const maxWorkspaceText = 1 << 20

type FileWorkspace struct {
	Root string `json:"root"`
}

type WorkspaceEntry struct {
	Name      string `json:"name"`
	Directory bool   `json:"directory"`
	Bytes     int64  `json:"bytes,omitempty"`
}

type WorkspacePage struct {
	Items []WorkspaceEntry `json:"items"`
	Next  string           `json:"next,omitempty"`
}

type WorkspaceText struct {
	Path   string `json:"path"`
	Text   string `json:"text"`
	SHA256 string `json:"sha256"`
}

func openWorkspace(profile string) (*os.Root, error) {
	var workspace FileWorkspace
	if err := DecodeFile(profile, &workspace); err != nil {
		return nil, err
	}
	if err := privateDirectory(workspace.Root); err != nil {
		return nil, err
	}
	return os.OpenRoot(workspace.Root)
}

func ValidWorkspacePath(path string) bool {
	return fs.ValidPath(path) && validSitePath(path)
}

func ListWorkspace(ctx context.Context, profile, dir, after string) (WorkspacePage, error) {
	root, err := openWorkspace(profile)
	if err != nil {
		return WorkspacePage{}, err
	}
	defer func() { _ = root.Close() }()
	return listWorkspace(ctx, root, dir, after)
}

func listWorkspace(ctx context.Context, root *os.Root, dir, after string) (WorkspacePage, error) {
	page := WorkspacePage{Items: []WorkspaceEntry{}}
	if dir != "." && !ValidWorkspacePath(dir) || after != "" && (strings.Contains(after, "/") || !ValidWorkspacePath(after)) {
		return page, errSiteFiles
	}
	dirRoot, err := openFileDestination(root, dir+"/entry")
	if err != nil {
		return page, err
	}
	defer func() { _ = dirRoot.Close() }()
	file, err := dirRoot.Open(".")
	if err != nil {
		return page, err
	}
	defer func() { _ = file.Close() }()
	// 避免把异常大的目录完整加载到面板进程。
	const maxEntries = 10000
	entries, err := file.ReadDir(maxEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return page, err
	}
	if len(entries) > maxEntries {
		return page, errors.New("site directory exceeds the listing limit")
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return page, err
		}
		if entry.Name() <= after || !ValidWorkspacePath(entry.Name()) {
			continue
		}
		mode, err := entry.Info()
		if err != nil {
			return page, err
		}
		if !mode.IsDir() && !mode.Mode().IsRegular() {
			continue
		}
		if len(page.Items) == 100 {
			page.Next = page.Items[len(page.Items)-1].Name
			break
		}
		item := WorkspaceEntry{Name: entry.Name(), Directory: mode.IsDir()}
		if !item.Directory {
			item.Bytes = mode.Size()
		}
		page.Items = append(page.Items, item)
	}
	return page, nil
}

func ReadWorkspaceText(profile, path string) (WorkspaceText, error) {
	root, err := openWorkspace(profile)
	if err != nil {
		return WorkspaceText{}, err
	}
	defer func() { _ = root.Close() }()
	return readWorkspace(root, path, maxWorkspaceText)
}

func readWorkspace(root *os.Root, path string, limit int64) (WorkspaceText, error) {
	if !ValidWorkspacePath(path) {
		return WorkspaceText{}, errSiteFiles
	}
	dir, err := openFileDestination(root, path)
	if err != nil {
		return WorkspaceText{}, err
	}
	defer func() { _ = dir.Close() }()
	body, err := readLimitedWorkspaceText(dir, filepath.Base(path), limit)
	if err != nil {
		return WorkspaceText{}, err
	}
	return WorkspaceText{Path: path, Text: string(body), SHA256: sum(body)}, nil
}

func readWorkspaceText(dir *os.Root, name string) ([]byte, error) {
	return readLimitedWorkspaceText(dir, name, maxWorkspaceText)
}

func readLimitedWorkspaceText(dir *os.Root, name string, limit int64) ([]byte, error) {
	info, err := dir.Lstat(name)
	if err != nil || info.Size() > limit || !info.Mode().IsRegular() {
		return nil, errors.New("workspace text must be an existing regular file within bounds")
	}
	var file *os.File
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		file, err = openWorkspaceReadOnly(dir, name)
	} else {
		file, err = dir.Open(name)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return nil, errSiteFiles
	}
	body, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(body)) > limit || !validWorkspaceText(body) {
		return nil, errors.New("workspace editor accepts bounded UTF-8 text")
	}
	latest, err := file.Stat()
	if err != nil || latest.Size() != int64(len(body)) || latest.Size() != actual.Size() || !latest.ModTime().Equal(actual.ModTime()) {
		return nil, errSiteFiles
	}
	return body, nil
}

func validWorkspaceText(body []byte) bool {
	return len(body) <= maxWorkspaceText && utf8.Valid(body) && !strings.ContainsRune(string(body), 0)
}
