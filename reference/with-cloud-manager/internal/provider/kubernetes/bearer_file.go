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

func (cfg Config) WithBearerToken(token, tokenFile string) (Config, error) {
	cfg.Token, cfg.TokenFile, cfg.tokenSource = token, tokenFile, nil
	return cfg.WithResolvedBearerToken()
}

func (cfg Config) SharesBearerCredential(other Config) bool {
	if subtle.ConstantTimeCompare([]byte(cfg.Token), []byte(other.Token)) == 1 {
		return true
	}
	a, b := cfg.tokenSource, other.tokenSource
	return a != nil && b != nil && (a.path == b.path || os.SameFile(a.info, b.info))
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
