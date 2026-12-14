package delivery

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var errSiteClamd = errors.New("site ClamAV scanner did not return a valid result")
var clamSignature = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

type siteClamd struct {
	socket string
	info   os.FileInfo
}

func checkSiteClamd(ctx context.Context, socket string) (*siteClamd, error) {
	if !safeAbsolute(socket) {
		return nil, errSiteClamd
	}
	dir, err := os.Lstat(filepath.Dir(socket))
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0022 != 0 {
		return nil, errSiteClamd
	}
	info, err := os.Lstat(socket)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm()&0007 != 0 {
		return nil, errSiteClamd
	}
	daemon := &siteClamd{socket: socket, info: info}
	reply, err := daemon.exchange(ctx, "zPING\x00", nil)
	if err != nil || reply != "PONG" {
		return nil, errors.Join(errSiteClamd, err)
	}
	return daemon, nil
}

func (d *siteClamd) exchange(parent context.Context, command string, stream func(io.Writer) error) (_ string, retErr error) {
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	var dial net.Dialer
	conn, err := dial.DialContext(ctx, "unix", d.socket)
	if err != nil {
		return "", errSiteClamd
	}
	done := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { done <- conn.Close() })
	defer func() {
		if stop() {
			retErr = errors.Join(retErr, conn.Close())
		} else {
			retErr = errors.Join(retErr, ctx.Err(), <-done)
		}
	}()
	check, err := os.Lstat(d.socket)
	if err != nil || !os.SameFile(check, d.info) || check.Mode() != d.info.Mode() {
		return "", errSiteClamd
	}
	if _, err := io.WriteString(conn, command); err != nil {
		return "", errSiteClamd
	}
	if stream != nil {
		if err := stream(conn); err != nil {
			return "", err
		}
	}
	reader := bufio.NewReaderSize(conn, 512)
	reply, err := reader.ReadSlice(0)
	if err != nil {
		return "", errSiteClamd
	}
	if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
		return "", errSiteClamd
	}
	return string(reply[:len(reply)-1]), nil
}

func (d *siteClamd) scan(ctx context.Context, file io.Reader, size int64) (string, string, error) {
	hash := sha256.New()
	reply, err := d.exchange(ctx, "zINSTREAM\x00", func(dst io.Writer) error {
		reader := io.LimitReader(io.TeeReader(file, hash), size+1)
		return writeClamdStream(dst, reader, size)
	})
	if err != nil {
		return "", "", err
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	if reply == "stream: OK" {
		return digest, "", nil
	}
	chunk, framed := strings.CutPrefix(reply, "stream: ")
	signature, found := strings.CutSuffix(chunk, " FOUND")
	if !framed || !found || !clamSignature.MatchString(signature) {
		return "", "", errSiteClamd
	}
	return digest, signature, nil
}

type clamdChunkWriter struct{ dst io.Writer }

func (writer clamdChunkWriter) Write(data []byte) (int, error) {
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(data)))
	if n, err := writer.dst.Write(header[:]); err != nil || n != len(header) {
		return 0, errSiteClamd
	}
	n, err := writer.dst.Write(data)
	if err != nil || n != len(data) {
		return n, errSiteClamd
	}
	return n, nil
}

func writeClamdStream(dst io.Writer, source io.Reader, size int64) error {
	w := clamdChunkWriter{dst: dst}
	n, err := io.Copy(w, source)
	if err != nil {
		return err
	}
	if n != size {
		return errors.New("site file changed during ClamAV scan")
	}
	_, err = w.Write(nil)
	return err
}
