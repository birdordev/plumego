package delivery

import (
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type gatewayACMEIngress struct {
	issuer     *Gateway
	enrollment string
	root       string
	cache      string
	versions   string
}

func newGatewayACMEIngress(profile GatewayACMEProfile, gateway *Gateway, policySHA, authoritySHA string) (*gatewayACMEIngress, error) {
	p := profile.Ingress
	if !safeAbsolute(p.IssuerSocket) || p.IssuerSocket == gateway.profile.AdminSocket ||
		p.IssuerSocket == gateway.profile.TLSIngress.BackendSocket || privateDirectory(filepath.Dir(p.IssuerSocket)) != nil ||
		privateDirectory(p.StateDir) != nil {
		return nil, errGatewayACME
	}
	socket, err := os.Lstat(p.IssuerSocket)
	if err != nil || socket.Mode()&os.ModeSocket == 0 || socket.Mode().Perm()&0007 != 0 || os.SameFile(socket, gateway.socket) {
		return nil, errGatewayACME
	}
	enrollment := sum([]byte(strings.Join([]string{"site-tls-acme-enrollment-v1", gateway.profile.tlsIngressScope(),
		p.IssuerSocket, p.StateDir, profile.Domain, profile.Version, policySHA, authoritySHA}, "\x00")))
	root := filepath.Join(p.StateDir, enrollment)
	if !safeAbsolute(root) || strings.ContainsAny(root, "{}") {
		return nil, errGatewayACME
	}
	return &gatewayACMEIngress{issuer: &Gateway{socket: socket, client: protectedCaddyClient(p.IssuerSocket, socket)},
		enrollment: enrollment, root: root, cache: filepath.Join(root, "issuer"), versions: filepath.Join(root, "versions")}, nil
}

func (a gatewayACME) issuerGateway() *Gateway {
	if a.ingress != nil {
		return a.ingress.issuer
	}
	return a.gateway
}

func (a gatewayACME) validIngressIssuerHTTP(app caddyGatewayHTTP) bool {
	port := app.HTTPPort
	if port == 0 {
		port = 80
	}
	if port < 1 || port > 65535 || port == a.gateway.profile.TLSPort {
		return false
	}
	challengeListener := false
	for _, server := range app.Servers {
		if len(server.Routes) != 0 || len(server.Policies) != 0 || !server.AutoHTTPS.Disabled {
			return false
		}
		challengeListener = challengeListener || listensOnPort(server.Listen, port)
	}
	return a.profile.Challenge == acmeDNS01 || challengeListener
}

func (i gatewayACMEIngress) prepareStorage() error {
	for _, path := range []string{i.root, i.cache, i.versions} {
		err := os.Mkdir(path, 0700)
		if (err != nil && !errors.Is(err, os.ErrExist)) || privateDirectory(path) != nil {
			return errors.Join(errGatewayACME, err)
		}
	}
	return nil
}

type ingressACMECandidate struct {
	record ingressCertificate
	chain  []byte
	key    []byte
}

func (a gatewayACME) ingressCandidate() (ingressACMECandidate, error) {
	i := a.ingress
	if privateDirectory(i.root) != nil || privateDirectory(i.cache) != nil || privateDirectory(i.versions) != nil {
		return ingressACMECandidate{}, errGatewayACME
	}
	// 每项策略拥有独立的 Caddy 存储，只接受单一签发机构的确切域名路径。
	issuers := filepath.Join(i.cache, "certificates")
	if err := privateDirectory(issuers); err != nil {
		return ingressACMECandidate{}, err
	}
	dir, err := os.Open(issuers)
	if err != nil {
		return ingressACMECandidate{}, err
	}
	entries, scanErr := dir.ReadDir(2)
	if errors.Is(scanErr, io.EOF) {
		scanErr = nil
	}
	if err := errors.Join(scanErr, dir.Close()); err != nil || len(entries) != 1 || !entries[0].IsDir() {
		return ingressACMECandidate{}, errors.Join(errGatewayACME, err)
	}
	issuer := filepath.Join(issuers, entries[0].Name())
	domain := a.site.domain
	path := filepath.Join(issuer, domain)
	if privateDirectory(issuer) != nil || privateDirectory(path) != nil {
		return ingressACMECandidate{}, errGatewayACME
	}
	chain, key, certificates, err := readGatewayCertificatePair(filepath.Join(path, domain+".crt"), filepath.Join(path, domain+".key"), domain)
	if err != nil {
		return ingressACMECandidate{}, err
	}
	digest := sha256.Sum256(chain)
	version := "acme-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:]))
	bundle := describeGatewayCertificate(domain, version, chain, certificates[0])
	if bundle.SelfSigned || verifyGatewayCertificate(certificates, domain, a.gateway.ca) != nil {
		clear(key)
		return ingressACMECandidate{}, errGatewayACME
	}
	return ingressACMECandidate{record: ingressCertificate{Directory: filepath.Join(i.versions, version),
		Bundle: bundle, ACME: i.enrollment}, chain: chain, key: key}, nil
}

func (a gatewayACME) publishIngressCandidate(c ingressACMECandidate) error {
	record := c.record
	_, err := os.Lstat(record.Directory)
	if errors.Is(err, os.ErrNotExist) {
		_, err := publishGatewayCertificate(record.Directory, record.Bundle, c.chain, c.key)
		return err
	}
	if err != nil {
		return err
	}
	bundle, err := loadGatewayCertificate(record.Directory, a.site.domain, a.gateway.ca)
	if err != nil || bundle != record.Bundle {
		return errors.Join(errGatewayACME, err)
	}
	return nil
}
