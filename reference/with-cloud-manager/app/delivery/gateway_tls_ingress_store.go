package delivery

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const tlsIngressStateFile = "ingress-certificates.json"
const maxTLSIngressCertificates = 24

var errTLSIngress = errors.New("cannot verify the managed TLS ingress")

type GatewayTLSIngress struct {
	ListenIP      string `json:"listen_ip"`
	BackendSocket string `json:"backend_socket"`
	StateDir      string `json:"state_directory"`
}

func (i GatewayTLSIngress) valid() bool {
	return (i.ListenIP == "127.0.0.1" || i.ListenIP == "0.0.0.0") &&
		safeAbsolute(i.BackendSocket) && !strings.Contains(i.BackendSocket, "|") && filepath.Dir(i.BackendSocket) != "/" &&
		safeAbsolute(i.StateDir) && i.StateDir != "/"
}

func (i GatewayTLSIngress) listenBackend() string {
	return "unix/" + i.BackendSocket + "|0600"
}

func (i GatewayTLSIngress) checkBackendSocket() error {
	if err := privateDirectory(filepath.Dir(i.BackendSocket)); err != nil {
		return err
	}
	info, err := os.Lstat(i.BackendSocket)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm()&0077 != 0 {
		return errTLSIngress
	}
	return nil
}

func (p GatewayProfile) tlsIngressScope() string {
	i := p.TLSIngress
	return sum([]byte(strings.Join([]string{"site-tls-ingress-v1", p.Name, p.AdminSocket, p.RootCA,
		strconv.Itoa(p.TLSPort), i.ListenIP, i.BackendSocket, i.StateDir}, "\x00")))
}

func (i GatewayTLSIngress) openStateDirectory() (*os.Root, error) {
	before, err := os.Lstat(i.StateDir)
	if err != nil || !before.IsDir() || before.Mode().Perm()&0077 != 0 {
		return nil, errors.Join(errTLSIngress, err)
	}
	root, err := os.OpenRoot(i.StateDir)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(before, opened) || opened.Mode().Perm()&0077 != 0 {
		return nil, errors.Join(errTLSIngress, err, root.Close())
	}
	return root, nil
}

type ingressCertificate struct {
	Directory string                   `json:"directory"`
	Bundle    GatewayCertificateBundle `json:"bundle"`
	ACME      string                   `json:"acme_enrollment,omitempty"`
}

type tlsIngressState struct {
	Scope    string                        `json:"scope"`
	Revision string                        `json:"revision"`
	Sites    map[string]ingressCertificate `json:"sites"`
}

func readTLSIngressState(root *os.Root, scope string) (tlsIngressState, error) {
	info, err := root.Lstat(tlsIngressStateFile)
	if err == nil && info.Size() > 64<<10 {
		return tlsIngressState{}, errTLSIngress
	}
	raw, err := readSiteDestination(root, tlsIngressStateFile)
	if errors.Is(err, os.ErrNotExist) {
		return tlsIngressState{Scope: scope, Sites: make(map[string]ingressCertificate)}, nil
	}
	var state tlsIngressState
	if err != nil || len(raw) > 64<<10 || decodeSiteJSON(raw, &state) != nil || state.Scope != scope ||
		!identifier(state.Revision) || state.Sites == nil || len(state.Sites) > maxTLSIngressCertificates {
		return state, errors.Join(errTLSIngress, err)
	}
	for domain, record := range state.Sites {
		if !record.valid(domain) {
			return state, errTLSIngress
		}
	}
	return state, nil
}

func (record ingressCertificate) valid(domain string) bool {
	b := record.Bundle
	return validDomain(domain) && b.Domain == domain && safeAbsolute(record.Directory) &&
		versionPattern.MatchString(b.Version) && hexDigestPattern.MatchString(b.LeafSHA) &&
		hexDigestPattern.MatchString(b.ChainSHA) && validRecoveryProtectionDeadline(b.ExpiresAt) &&
		(record.ACME == "" || hexDigestPattern.MatchString(record.ACME) && !b.SelfSigned)
}

func replaceTLSIngressState(root *os.Root, state tlsIngressState) (_ bool, retErr error) {
	raw, err := json.Marshal(state)
	if err != nil {
		return false, err
	}
	staged := ".ingress-certificates-" + rand.Text()
	// 复用站点发布路径完成独占创建、写入和 fsync。
	if err := publishSiteContent(root, staged, raw); err != nil {
		if removeErr := root.Remove(staged); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
		return false, err
	}
	renamed := false
	defer func() {
		if !renamed {
			retErr = errors.Join(retErr, root.Remove(staged))
		}
	}()
	if err := root.Rename(staged, tlsIngressStateFile); err != nil {
		return false, err
	}
	renamed = true
	return true, syncWorkspaceFolder(root)
}
