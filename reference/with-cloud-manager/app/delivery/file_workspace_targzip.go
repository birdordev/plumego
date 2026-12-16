package delivery

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

func newWorkspaceTarWriter(dst io.Writer) (func(string, int64) (io.Writer, error), func() error) {
	compressed := gzip.NewWriter(dst)
	writer := tar.NewWriter(compressed)
	return func(name string, size int64) (io.Writer, error) {
		err := writer.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Size: size, Mode: 0600})
		return writer, err
	}, func() error { return errors.Join(writer.Close(), compressed.Close()) }
}

func extractWorkspaceTarGzip(ctx context.Context, root *os.Root, src io.Reader, limits workspaceArchiveLimits) (retErr error) {
	const metadataBudget = 4 << 20
	input := bufio.NewReader(workspaceCopyReader{ctx: ctx, source: src})
	compressed, err := gzip.NewReader(input)
	if err != nil {
		return errors.Join(errSiteFiles, err)
	}
	defer func() { retErr = errors.Join(retErr, compressed.Close()) }()
	compressed.Multistream(false)
	body := &io.LimitedReader{R: workspaceCopyReader{ctx: ctx, source: compressed}, N: limits.tree + metadataBudget}
	reader := tar.NewReader(body)
	seen, nodes := map[string]bool{}, map[string]bool{}
	remaining := limits.tree
	for count := 0; ; count++ {
		before := body.N
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			if before-body.N < 1024 {
				return fmt.Errorf("verify tar end records: %w", errSiteFiles)
			}
			break
		}
		if err != nil || count >= workspaceArchiveEntries || hasSparseTarMetadata(header) {
			return fmt.Errorf("verify tar header: %w", errors.Join(errSiteFiles, err))
		}
		directory := header.Typeflag == tar.TypeDir
		name := strings.TrimPrefix(header.Name, "./")
		if directory {
			name = strings.TrimSuffix(name, "/")
			if (header.Name == "./" || header.Name == ".") && header.Size == 0 && !seen["."] {
				seen["."] = true
				continue
			}
		}
		if !ValidWorkspacePath(name) || seen[name] || !directory && header.Typeflag != tar.TypeReg ||
			header.Size < 0 || header.Size > min(remaining, limits.file) || directory && header.Size != 0 {
			return fmt.Errorf("verify tar member: %w", errSiteFiles)
		}
		seen[name] = true
		if err := reserveWorkspaceArchivePath(nodes, name, directory); err != nil {
			return err
		}
		if directory {
			if err := root.MkdirAll(name, 0700); err != nil {
				return err
			}
			continue
		}
		if err := root.MkdirAll(path.Dir(name), 0700); err != nil {
			return err
		}
		out, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, copyErr := io.CopyN(out, reader, header.Size)
		if err := errors.Join(copyErr, out.Sync(), out.Close()); err != nil {
			return err
		}
		remaining -= header.Size
	}
	if len(nodes) == 0 {
		return errSiteFiles
	}
	// Consume the tar padding and gzip footer so a failed checksum cannot publish.
	if err := readTarPadding(body); err != nil {
		return err
	}
	if body.N == 0 {
		return fmt.Errorf("verify tar size: %w", errSiteFiles)
	}
	// Some tar writers pad a streamed archive to their output block boundary.
	return readTarPadding(input)
}

func hasSparseTarMetadata(h *tar.Header) bool {
	for key := range h.PAXRecords {
		if strings.HasPrefix(key, "GNU.sparse.") || key == "SCHILY.realsize" {
			return true
		}
	}
	return false
}

func reserveWorkspaceArchivePath(nodes map[string]bool, name string, directory bool) error {
	if kind, exists := nodes[name]; exists && (!kind || !directory) {
		return errSiteFiles
	}
	nodes[name] = directory
	for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
		if kind, exists := nodes[parent]; exists {
			if !kind {
				return errSiteFiles
			}
			break
		}
		nodes[parent] = true
	}
	if len(nodes) > workspaceArchiveEntries {
		return errSiteFiles
	}
	return nil
}

func readTarPadding(body io.Reader) error {
	var buf [4096]byte
	for {
		n, err := body.Read(buf[:])
		for _, b := range buf[:n] {
			if b != 0 {
				return errSiteFiles
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
