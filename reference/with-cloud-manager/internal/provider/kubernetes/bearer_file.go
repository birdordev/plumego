package kubernetes

import (
	"crypto/subtle"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxBearerTokenBytes = 8192

var errInvalidBearer = errors.New("invalid Kubernetes bearer credential")

type bearerFileSource struct {
	path string
	info os.FileInfo
}

// WithResolvedBearerToken 为本次采集或操作固定凭据，避免在同一轮读取中混用权限。
func (cfg Config) WithResolvedBearerToken() (Config, error) {
	if cfg.ServiceAccount != nil && !cfg.ServiceAccount.valid() {
		return Config{}, errInvalidBearer
	}
	if cfg.TokenFile != "" {
		if cfg.Token != "" || !filepath.IsAbs(cfg.TokenFile) {
			return Config{}, errInvalidBearer
		}
		token, source, err := readBearerFile(filepath.Clean(cfg.TokenFile))
		if err != nil {
			return Config{}, err
		}
		cfg.Token, cfg.TokenFile, cfg.tokenSource = token, "", source
	}
	if len(cfg.Token) > maxBearerTokenBytes || !bearerToken.MatchString(cfg.Token) {
		return Config{}, errInvalidBearer
	}
	return cfg, nil
}

func (cfg Config) WithBearerCredential(token, tokenFile string, account *ServiceAccountBinding) (Config, error) {
	cfg.Token, cfg.TokenFile, cfg.tokenSource = token, tokenFile, nil
	cfg.ServiceAccount = account
	return cfg.WithResolvedBearerToken()
}

func (cfg Config) IndependentBearerCredential(other Config) bool {
	a, b := cfg.ServiceAccount, other.ServiceAccount
	if (a == nil) != (b == nil) || (a != nil && (a.UID == b.UID || a.username() == b.username())) {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(cfg.Token), []byte(other.Token)) == 1 {
		return false
	}
	first, second := cfg.tokenSource, other.tokenSource
	return first == nil || second == nil || (first.path != second.path && !os.SameFile(first.info, second.info))
}

func readBearerFile(path string) (string, *bearerFileSource, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return "", nil, errInvalidBearer
	}
	defer func() { _ = root.Close() }()
	name := filepath.Base(path)
	info, err := root.Stat(name)
	if err != nil || !privateBearerFile(info) {
		return "", nil, errInvalidBearer
	}
	f, err := root.Open(name)
	if err != nil {
		return "", nil, errInvalidBearer
	}
	defer func() { _ = f.Close() }()
	info, err = f.Stat()
	if err != nil || !privateBearerFile(info) {
		return "", nil, errInvalidBearer
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBearerTokenBytes+3))
	if err != nil || len(data) > maxBearerTokenBytes+2 {
		return "", nil, errInvalidBearer
	}
	value := strings.TrimSuffix(string(data), "\n")
	if len(value) != len(data) {
		value = strings.TrimSuffix(value, "\r")
	}
	return value, &bearerFileSource{path: path, info: info}, nil
}

func privateBearerFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0 && info.Size() > 0 && info.Size() <= maxBearerTokenBytes+2
}
