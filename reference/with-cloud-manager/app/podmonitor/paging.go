package podmonitor

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func podOrdering(sort string) (string, error) {
	switch sort {
	case "", "uid":
		return "p.uid", nil
	case "name":
		return "p.name", nil
	case "state":
		return "p.state", nil
	default:
		return "", ErrInvalid
	}
}

func podSortValue(sort string, item Item) string {
	switch sort {
	case "name":
		return item.Name
	case "state":
		return item.State
	default:
		return item.UID
	}
}

type podPageCursor struct {
	generation int64
	value      string
	uid        string
}

func podPageFingerprint(scope identity.Scope, query Query) string {
	fields := []string{scope.Tenant, scope.Project, query.Cluster, query.Namespace,
		query.State, query.Node, query.Search, query.UID, query.Owner, query.Sort}
	digest := sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	return hex.EncodeToString(digest[:])
}

func readPodPageCursor(raw, fingerprint string) (podPageCursor, error) {
	if raw == "" {
		return podPageCursor{}, nil
	}
	if len(raw) > 1024 {
		return podPageCursor{}, ErrInvalid
	}
	value, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return podPageCursor{}, ErrInvalid
	}
	fields := strings.Split(string(value), "\x00")
	if len(fields) != 4 || fields[1] != fingerprint || !provider.ValidWorkloadName(fields[2]) && !provider.ValidWorkloadUID(fields[2]) ||
		!provider.ValidWorkloadUID(fields[3]) {
		return podPageCursor{}, ErrInvalid
	}
	generation, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || generation < 1 {
		return podPageCursor{}, ErrInvalid
	}
	return podPageCursor{generation: generation, value: fields[2], uid: fields[3]}, nil
}

func writePodPageCursor(generation int64, fingerprint, value, uid string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strings.Join([]string{
		strconv.FormatInt(generation, 10), fingerprint, value, uid,
	}, "\x00")))
}
