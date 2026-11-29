package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"time"
)

type webhookListenerConfig struct {
	Listen          string `json:"listen"`
	CertificateFile string `json:"certificate_file,omitempty"`
	PrivateKeyFile  string `json:"private_key_file,omitempty"`
}

func (c webhookListenerConfig) valid() bool {
	host, port, err := net.SplitHostPort(c.Listen)
	tlsEnabled := c.CertificateFile != "" && c.PrivateKeyFile != ""
	ip, parseErr := netip.ParseAddr(host)
	return err == nil && port != "" && (c.CertificateFile == "") == (c.PrivateKeyFile == "") &&
		(tlsEnabled || (parseErr == nil && ip.Unmap().IsLoopback()))
}

func serveWebhookListener(ctx context.Context, handler http.Handler, cfg webhookListenerConfig, name string) error {
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 35 * time.Second, IdleTimeout: 45 * time.Second}
	var listenerConfig net.ListenConfig
	listener, err := listenerConfig.Listen(ctx, "tcp", cfg.Listen)
	if err != nil {
		return errors.New("cannot open " + name + " listener")
	}
	defer func() { _ = listener.Close() }()
	done := make(chan error, 1)
	go func() {
		if cfg.CertificateFile != "" {
			done <- server.ServeTLS(listener, cfg.CertificateFile, cfg.PrivateKeyFile)
			return
		}
		done <- server.Serve(listener)
	}()
	select {
	case <-ctx.Done():
		drain, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(drain); err != nil {
			_ = server.Close()
			<-done
			return errors.New(name + " drain timed out")
		}
		if err := <-done; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return errors.New(name + " stopped")
		}
		return nil
	case <-done:
		return errors.New(name + " stopped")
	}
}
