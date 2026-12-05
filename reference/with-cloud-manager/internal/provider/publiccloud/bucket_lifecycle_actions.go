package publiccloud

import (
	"encoding/xml"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

type bucketLifecycleXMLField struct {
	XMLName  xml.Name
	Value    string     `xml:",chardata"`
	Children []xml.Name `xml:",any"`
}

type bucketLifecycleXMLAction struct {
	XMLName xml.Name
	Fields  []bucketLifecycleXMLField `xml:",any"`
	Text    string                    `xml:",chardata"`
}

func summarizeLifecycleRule(vendor string, nodes []bucketLifecycleXMLAction) (provider.BucketLifecycle, bool) {
	var result provider.BucketLifecycle
	unique := make(map[string]bool, 3)
	for _, node := range nodes {
		name := node.XMLName.Local
		switch name {
		case "ID", "Prefix", "Filter", "Tag", "AtimeBase":
			continue
		case "Transition", "NoncurrentVersionTransition":
		default:
			if unique[name] {
				return result, false
			}
			unique[name] = true
		}
		fields, valid := lifecycleActionFields(node)
		if !valid {
			return result, false
		}
		switch name {
		case "Expiration":
			current, markers, valid := lifecycleExpiration(vendor, fields)
			if !valid {
				return result, false
			}
			result.CurrentExpirationRules, result.DeleteMarkerRules = current, markers
		case "NoncurrentVersionExpiration":
			if !lifecycleDays(fields["NoncurrentDays"], false) {
				return result, false
			}
			result.PreviousExpirationRules = 1
		case "Transition", "NoncurrentVersionTransition":
			if !lifecycleTransition(vendor, name, fields) {
				return result, false
			}
			result.TransitionRules = 1
		case "AbortMultipartUpload", "AbortIncompleteMultipartUpload":
			if !lifecycleMultipartCleanup(vendor, name, fields) {
				return result, false
			}
			result.MultipartCleanupRules = 1
		default:
			return result, false
		}
	}
	return result, len(unique) != 0 || result.TransitionRules != 0
}

func lifecycleActionFields(node bucketLifecycleXMLAction) (map[string]bucketLifecycleXMLField, bool) {
	if strings.TrimSpace(node.Text) != "" || len(node.Fields) == 0 {
		return nil, false
	}
	fields := make(map[string]bucketLifecycleXMLField, len(node.Fields))
	for _, field := range node.Fields {
		name := field.XMLName.Local
		if _, exists := fields[name]; exists || (len(field.Children) != 0 && name != "AccessFrequency") {
			return nil, false
		}
		fields[name] = field
	}
	return fields, true
}

func lifecycleExpiration(vendor string, fields map[string]bucketLifecycleXMLField) (current, markers int, valid bool) {
	var markerDisabled, hasAccessTime bool
	for name, field := range fields {
		switch {
		case name == "Days" && lifecycleDays(field, false):
			current++
		case name == lifecycleDateField(vendor) && lifecycleDate(field):
			current++
		case name == "ExpiredObjectDeleteMarker":
			switch field.Value {
			case "true":
				markers = 1
			case "false":
				markerDisabled = true
			default:
				return 0, 0, false
			}
		case name == "IsAccessTime" && vendor == provider.AlibabaECS && (field.Value == "true" || field.Value == "false"):
			hasAccessTime = true
		default:
			return 0, 0, false
		}
	}
	if current > 1 || (current == 1 && markers == 1 && vendor != provider.HuaweiECS) || (hasAccessTime && current == 0) {
		return 0, 0, false
	}
	return current, markers, current+markers > 0 || (markerDisabled && vendor != provider.AlibabaECS)
}

func lifecycleTransition(vendor, name string, fields map[string]bucketLifecycleXMLField) bool {
	if strings.TrimSpace(fields["StorageClass"].Value) == "" {
		return false
	}
	access, frequency := fields["AccessFrequency"]
	if frequency {
		_, days := fields["Days"]
		_, noncurrentDays := fields["NoncurrentDays"]
		_, date := fields[lifecycleDateField(vendor)]
		return vendor == provider.TencentCVM && len(access.Children) != 0 && !days && !noncurrentDays && !date
	}
	if name == "NoncurrentVersionTransition" {
		return lifecycleDays(fields["NoncurrentDays"], true)
	}
	return lifecycleDayOrDate(fields, "Days", lifecycleDateField(vendor), true)
}

func lifecycleMultipartCleanup(vendor, name string, fields map[string]bucketLifecycleXMLField) bool {
	if vendor == provider.AlibabaECS {
		return name == "AbortMultipartUpload" && lifecycleDayOrDate(fields, "Days", "CreatedBeforeDate", false)
	}
	return name == "AbortIncompleteMultipartUpload" && len(fields) == 1 && lifecycleDays(fields["DaysAfterInitiation"], false)
}

func lifecycleDateField(vendor string) string {
	if vendor == provider.AlibabaECS {
		return "CreatedBeforeDate"
	}
	return "Date"
}

func lifecycleDayOrDate(fields map[string]bucketLifecycleXMLField, daysName, dateName string, allowZero bool) bool {
	days, hasDays := fields[daysName]
	date, hasDate := fields[dateName]
	return hasDays != hasDate && (lifecycleDays(days, allowZero) || lifecycleDate(date))
}

func lifecycleDays(field bucketLifecycleXMLField, allowZero bool) bool {
	n, err := strconv.ParseInt(field.Value, 10, 32)
	return err == nil && (n > 0 || n == 0 && allowZero)
}

func lifecycleDate(field bucketLifecycleXMLField) bool {
	_, err := time.Parse(time.RFC3339, field.Value)
	return err == nil
}
