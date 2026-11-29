package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"time"

	bridgehttp "with-cloud-manager/app/handlers/ticketbridge"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/app/services/ticketbridge"
)

type ticketBridgeProfile struct {
	ticketbridge.Config
	bridgehttp.SigningConfig
	Listen          string `json:"listen"`
	CertificateFile string `json:"certificate_file,omitempty"`
	PrivateKeyFile  string `json:"private_key_file,omitempty"`
}

func runTicketBridge(ctx context.Context, path string) error {
	var profile ticketBridgeProfile
	if err := cloud.LoadPrivateProfile(path, &profile); err != nil {
		return err
	}
	host, port, err := net.SplitHostPort(profile.Listen)
	tlsEnabled := profile.CertificateFile != "" && profile.PrivateKeyFile != ""
	ip, parseErr := netip.ParseAddr(host)
	if err != nil || port == "" || (profile.CertificateFile == "") != (profile.PrivateKeyFile == "") ||
		(!tlsEnabled && (parseErr != nil || !ip.Unmap().IsLoopback())) {
		return ticketbridge.ErrConfig
	}
	service, err := ticketbridge.New(profile.Config, nil)
	if err != nil {
		return err
	}
	handler, err := bridgehttp.New(service, profile.SigningConfig)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 35 * time.Second, IdleTimeout: 45 * time.Second}
	var listenerConfig net.ListenConfig
	listener, err := listenerConfig.Listen(ctx, "tcp", profile.Listen)
	if err != nil {
		return errors.New("cannot open change ticket bridge listener")
	}
	defer func() { _ = listener.Close() }()
	done := make(chan error, 1)
	go func() {
		if tlsEnabled {
			done <- server.ServeTLS(listener, profile.CertificateFile, profile.PrivateKeyFile)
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
			return errors.New("change ticket bridge drain timed out")
		}
		if err := <-done; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return errors.New("change ticket bridge stopped")
		}
		return nil
	case <-done:
		return errors.New("change ticket bridge stopped")
	}
}
