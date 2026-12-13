package apitest

import (
	"crypto/tls"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/delivery"
)

func failedAlertSMTP(t *testing.T) (delivery.SMTPConfig, *atomic.Bool, <-chan string) {
	t.Helper()
	certs := httptest.NewTLSServer(http.NotFoundHandler())
	keyPair := certs.TLS.Certificates[0]
	ca := filepath.Join(t.TempDir(), "relay-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certs.Certificate().Raw}), 0600); err != nil {
		certs.Close()
		t.Fatal(err)
	}
	certs.Close()
	listener, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{keyPair}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	reject := &atomic.Bool{}
	reject.Store(true)
	messages := make(chan string, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err != nil {
				t.Errorf("fixture SMTP accept: %v", err)
				return
			}
			if err := serveAlertSMTP(conn, reject, messages); err != nil {
				t.Errorf("fixture SMTP exchange: %v", err)
			}
		}
	}()
	t.Cleanup(func() {
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
		<-done
	})
	return delivery.SMTPConfig{Address: listener.Addr().String(), TLSMode: "implicit", CAFile: ca,
		From: "alerts@example.invalid", To: []string{"private-recipient@example.invalid"}}, reject, messages
}

func serveAlertSMTP(conn net.Conn, reject *atomic.Bool, messages chan<- string) (retErr error) {
	pipe := textproto.NewConn(conn)
	defer func() { retErr = errors.Join(retErr, pipe.Close()) }()
	if err := conn.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		return err
	}
	if err := pipe.PrintfLine("220 fixture service ready"); err != nil {
		return err
	}
	for {
		command, err := pipe.ReadLine()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch verb := strings.SplitN(command, " ", 2)[0]; verb {
		case "EHLO", "HELO", "MAIL", "RCPT":
			if err := pipe.PrintfLine("250 accepted"); err != nil {
				return err
			}
		case "DATA":
			if err := pipe.PrintfLine("354 end the message with a dot"); err != nil {
				return err
			}
			raw, err := io.ReadAll(io.LimitReader(pipe.DotReader(), 64<<10))
			if err != nil {
				return err
			}
			select {
			case messages <- string(raw):
			default:
				return errors.New("fixture SMTP received unexpected deliveries")
			}
			if reject.Load() {
				return pipe.PrintfLine("550 fixture delivery refused")
			}
			return pipe.PrintfLine("250 fixture delivered")
		default:
			return pipe.PrintfLine("502 unsupported command")
		}
	}
}
