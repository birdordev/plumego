package publiccloud

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"with-cloud-manager/internal/provider"
)

var (
	ErrInvalidInventoryNotice = errors.New("invalid native inventory notification")
	ErrForeignInventoryNotice = errors.New("native inventory notification scope mismatch")
)

var noticeRegion = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

type InventoryNotice struct {
	RemoteIdentity string          `json:"remote_identity"`
	Region         string          `json:"region"`
	Event          json.RawMessage `json:"event"`
}

type InventoryNoticeScope struct {
	Provider       string
	RemoteIdentity string
}

func (notice InventoryNotice) EventID(scope InventoryNoticeScope) (string, error) {
	if !noticeRegion.MatchString(notice.Region) || notice.Region == "global" {
		return "", ErrInvalidInventoryNotice
	}
	if scope.RemoteIdentity == "" || notice.RemoteIdentity != scope.RemoteIdentity {
		return "", ErrForeignInventoryNotice
	}
	event, err := parseNoticeObject(notice.Event)
	if err != nil {
		return "", err
	}
	var id string
	switch scope.Provider {
	case provider.TencentCVM:
		id, err = tencentInventoryNotice(event, notice.Region, scope.RemoteIdentity)
	case provider.AlibabaECS:
		id, err = alibabaInventoryNotice(event, notice.Region, scope.RemoteIdentity)
	case provider.HuaweiECS:
		id, err = huaweiInventoryNotice(event, notice.Region, scope.RemoteIdentity)
	default:
		return "", ErrForeignInventoryNotice
	}
	if err != nil {
		return "", err
	}
	if id == "" || len(id) > 256 || strings.TrimSpace(id) != id {
		return "", ErrInvalidInventoryNotice
	}
	sum := sha256.Sum256([]byte(id))
	return "native:" + scope.Provider + ":" + hex.EncodeToString(sum[:]), nil
}

type noticeObject map[string]json.RawMessage

func parseNoticeObject(raw json.RawMessage) (noticeObject, error) {
	var object noticeObject
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return nil, ErrInvalidInventoryNotice
	}
	return object, nil
}

func (object noticeObject) text(key string) string {
	var value string
	if json.Unmarshal(object[key], &value) != nil {
		return ""
	}
	return value
}

func (object noticeObject) matchesIfPresent(key, expected string) bool {
	_, exists := object[key]
	return !exists || object.text(key) == expected
}
