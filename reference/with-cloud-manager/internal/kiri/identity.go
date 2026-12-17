// Package kiri 统一站点 API 与备份工具对 Kiri 实例的身份核验。
package kiri

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"time"
)

const MarkerName = "plumego-kiri-identity"
const Prefix = "kiri-"

type Marker struct {
	Name, Scope, Driver string
	CreatedAt           time.Time
	Labels              map[string]string
	Options             map[string]string
}

func (m Marker) Identity() (string, error) {
	host, err := os.Hostname()
	nonce := m.Labels["dev.plumego.kiri.instance"]
	raw, decodeErr := hex.DecodeString(nonce)
	if err != nil || host == "" || m.Name != MarkerName || m.Scope != "local" || m.Driver != "local" || len(m.Options) != 0 ||
		m.CreatedAt.IsZero() || decodeErr != nil || len(raw) != 32 || hex.EncodeToString(raw) != nonce || nonce == strings.Repeat("0", 64) {
		return "", errors.New("invalid Kiri instance marker")
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{"plumego-kiri-v1", host, nonce, m.CreatedAt.UTC().Format(time.RFC3339Nano)}, "\x00")))
	return Prefix + hex.EncodeToString(sum[:]), nil
}
