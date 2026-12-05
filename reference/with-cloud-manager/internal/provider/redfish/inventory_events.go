package redfish

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"

	"with-cloud-manager/internal/provider"
)

const InventoryEventIDPrefix = "native:redfish:"
const maxEventsPerDelivery = 1024

var (
	ErrInvalidEventDelivery = errors.New("invalid Redfish event delivery")
	ErrForeignEventDelivery = errors.New("event delivery does not match the Redfish scope")
	redfishEventSchema      = regexp.MustCompile(`^#Event\.v[0-9]+_[0-9]+_[0-9]+\.Event$`)
	redfishMessageID        = regexp.MustCompile(`^[A-Za-z0-9]+\.[0-9]+\.[0-9]+\.[A-Za-z0-9.]+$`)
)

// EventDelivery 使用 Redfish 字段的原始大小写，并允许标准扩展字段。
type EventDelivery map[string]json.RawMessage

func (delivery EventDelivery) Digest() (string, error) {
	data, err := json.Marshal(delivery)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

type InventoryEvents struct {
	Site       string
	IDs        []string
	Ignored    int
	Duplicates int
}

func (delivery EventDelivery) InventoryEvents(identity string) (InventoryEvents, error) {
	remote, ok := strings.CutPrefix(identity, provider.Redfish+":")
	uuid, site, hasSite := strings.Cut(remote, ":")
	if !ok || !hasSite || !ValidUUID(uuid) || !siteID.MatchString(site) || site == "global" {
		return InventoryEvents{}, ErrForeignEventDelivery
	}
	schema, err := eventText(delivery["@odata.type"], 128)
	if err != nil || (schema != "" && !redfishEventSchema.MatchString(schema)) {
		return InventoryEvents{}, ErrInvalidEventDelivery
	}
	deliveryContext, err := eventText(delivery["Context"], 128)
	if err != nil {
		return InventoryEvents{}, err
	}
	if deliveryContext != "" && deliveryContext != identity {
		return InventoryEvents{}, ErrForeignEventDelivery
	}
	var records []map[string]json.RawMessage
	if err := json.Unmarshal(delivery["Events"], &records); err != nil || len(records) == 0 || len(records) > maxEventsPerDelivery {
		return InventoryEvents{}, ErrInvalidEventDelivery
	}
	result := InventoryEvents{Site: site, IDs: make([]string, 0, len(records))}
	seen := make(map[string]struct{}, len(records))
	for _, record := range records {
		if record == nil {
			return InventoryEvents{}, ErrInvalidEventDelivery
		}
		memberContext, err := eventText(record["Context"], 128)
		if err != nil {
			return InventoryEvents{}, err
		}
		if (memberContext != "" && memberContext != identity) || (memberContext == "" && deliveryContext == "") {
			return InventoryEvents{}, ErrForeignEventDelivery
		}
		key, err := inventoryEventKey(record)
		if err != nil {
			return InventoryEvents{}, err
		}
		if key == "" {
			result.Ignored++
			continue
		}
		id := inventoryEventDigest(identity, key)
		if _, duplicate := seen[id]; duplicate {
			result.Duplicates++
			continue
		}
		seen[id] = struct{}{}
		result.IDs = append(result.IDs, id)
	}
	return result, nil
}

func InventoryEventReceiptID(identity, eventID string) (string, error) {
	if eventID == "" || !validEventText(eventID, 256) {
		return "", ErrInvalidEventDelivery
	}
	return inventoryEventDigest(identity, "id:"+eventID), nil
}

func ValidInventoryEventReceiptID(value string) bool {
	digest, ok := strings.CutPrefix(value, InventoryEventIDPrefix)
	if !ok || len(digest) != 2*sha256.Size || digest != strings.ToLower(digest) {
		return false
	}
	var decoded [sha256.Size]byte
	_, err := hex.Decode(decoded[:], []byte(digest))
	return err == nil
}

func inventoryEventDigest(identity, key string) string {
	digest := sha256.Sum256([]byte(identity + "\x00" + key))
	return InventoryEventIDPrefix + hex.EncodeToString(digest[:])
}

func inventoryEventKey(record map[string]json.RawMessage) (string, error) {
	if len(record["OriginOfCondition"]) == 0 {
		return "", nil
	}
	var origin map[string]json.RawMessage
	if err := json.Unmarshal(record["OriginOfCondition"], &origin); err != nil {
		return "", ErrInvalidEventDelivery
	}
	uri, err := eventText(origin["@odata.id"], 2048)
	if err != nil || uri == "" {
		return "", err
	}
	target, err := parseRedfishLink(uri)
	if err != nil || target.IsAbs() || target.Host != "" || target.RawQuery != "" {
		return "", ErrInvalidEventDelivery
	}
	path := strings.TrimSuffix(target.Path, "/")
	if path != rootPath+"Systems" && path != rootPath+"Chassis" &&
		!strings.HasPrefix(path, rootPath+"Systems/") && !strings.HasPrefix(path, rootPath+"Chassis/") {
		return "", nil
	}
	id, err := eventText(record["EventId"], 256)
	if err != nil || id != "" {
		return "id:" + id, err
	}
	message, err := eventText(record["MessageId"], 256)
	if err != nil || !redfishMessageID.MatchString(message) {
		return "", ErrInvalidEventDelivery
	}
	stamp, err := eventText(record["EventTimestamp"], 64)
	if err != nil {
		return "", err
	}
	when, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return "", ErrInvalidEventDelivery
	}
	arguments := []string{}
	if raw := record["MessageArgs"]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &arguments); err != nil {
			return "", ErrInvalidEventDelivery
		}
	}
	parts := []string{"event", when.UTC().Format(time.RFC3339Nano), path, message}
	encoded, err := json.Marshal(append(parts, arguments...))
	return string(encoded), err
}

func eventText(raw json.RawMessage, limit int) (string, error) {
	var value string
	if len(raw) == 0 {
		return "", nil
	}
	if err := json.Unmarshal(raw, &value); err != nil || !validEventText(value, limit) {
		return "", ErrInvalidEventDelivery
	}
	return value, nil
}

func validEventText(value string, limit int) bool {
	return len(value) <= limit && value == strings.TrimSpace(value) && !strings.ContainsFunc(value, unicode.IsControl)
}
