package delivery

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const packageMaxFile = 16 << 20
const packageMaxBytes = 64 << 20
const packageMaxFiles = 4096

const packagedSiteServer = `import os
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer

class Site(SimpleHTTPRequestHandler):
    def __init__(self, *args, **kwargs):
        super().__init__(*args, directory="/opt/site/www", **kwargs)

    def list_directory(self, path):
        self.send_error(404)
        return None

    def send_head(self):
        if self.path == "/readyz":
            self.send_response(204)
            self.end_headers()
            return None
        return super().send_head()

ThreadingHTTPServer(("0.0.0.0", 8080), Site).serve_forever()
`

// PackStaticSite exports a reproducible container build context from a dedicated site directory.
func PackStaticSite(root, image string, dst io.Writer) error {
	if !safeAbsolute(root) || !imagePattern.MatchString(image) {
		return errors.New("static site requires an absolute source directory and a pinned Python image")
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return errors.New("static site source must be a directory")
	}
	source := os.DirFS(root)
	var names []string
	var size int64
	entries := 0
	err = fs.WalkDir(source, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		entries++
		if entries > 2*packageMaxFiles || !validSitePath(name) {
			return errors.New("static site includes an unsupported path")
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > packageMaxFile || len(names) == packageMaxFiles {
			return errors.New("static site includes an unsupported file")
		}
		if size += info.Size(); size > packageMaxBytes {
			return errors.New("static site exceeds the package limits")
		}
		names = append(names, name)
		return nil
	})
	if err != nil {
		return err
	}
	index, err := fs.Stat(source, "index.html")
	if err != nil || !index.Mode().IsRegular() {
		return errors.New("static site requires index.html")
	}
	return writeStaticTar(root, image, names, dst)
}

func validSitePath(name string) bool {
	if len(name) > 512 {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") || len(part) > 128 || strings.ContainsAny(part, "\x00\\\r\n") {
			return false
		}
	}
	return true
}

func writeStaticTar(root, image string, names []string, dst io.Writer) error {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	tw := tar.NewWriter(dst)
	build := fmt.Sprintf("FROM %s\nWORKDIR /opt/site\nCOPY www ./www\nCOPY serve.py .\nUSER 10001:10001\nEXPOSE 8080\nENTRYPOINT [\"python\",\"-u\",\"/opt/site/serve.py\"]\n", image)
	for _, entry := range []struct{ name, data string }{{"Dockerfile", build}, {"serve.py", packagedSiteServer}} {
		if err := siteTarHeader(tw, entry.name, int64(len(entry.data))); err != nil {
			return err
		}
		if _, err := io.WriteString(tw, entry.data); err != nil {
			return err
		}
	}
	var total int64
	for _, name := range names {
		relative := filepath.FromSlash(name)
		listed, err := dir.Lstat(relative)
		if err != nil || !listed.Mode().IsRegular() {
			return errors.New("static source changed during packaging")
		}
		file, err := dir.Open(relative)
		if err != nil {
			return err
		}
		err = appendSiteFile(tw, name, file, listed, &total)
		if err := errors.Join(err, file.Close()); err != nil {
			return err
		}
	}
	return tw.Close()
}

func appendSiteFile(tw *tar.Writer, name string, file *os.File, listed os.FileInfo, total *int64) error {
	before, err := file.Stat()
	if err != nil || !os.SameFile(listed, before) || before.Size() > packageMaxFile {
		return errors.New("static source changed during packaging")
	}
	if *total += before.Size(); *total > packageMaxBytes {
		return errors.New("static site exceeds the package limits")
	}
	if err := siteTarHeader(tw, path.Join("www", name), before.Size()); err != nil {
		return err
	}
	if _, err := io.CopyN(tw, file, before.Size()); err != nil {
		return err
	}
	after, err := file.Stat()
	if err != nil || after.Size() != before.Size() || after.ModTime() != before.ModTime() {
		return errors.New("static source changed during packaging")
	}
	return nil
}

func siteTarHeader(tw *tar.Writer, name string, size int64) error {
	return tw.WriteHeader(&tar.Header{Name: name, Size: size, Mode: 0444, ModTime: time.Unix(0, 0)})
}
