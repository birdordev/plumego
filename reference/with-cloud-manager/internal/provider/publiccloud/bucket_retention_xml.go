package publiccloud

import (
	"encoding/xml"
	"io"
	"strconv"
	"strings"

	"with-cloud-manager/internal/provider"
)

type retentionXMLText struct {
	XMLName  xml.Name
	Value    string     `xml:",chardata"`
	Children []xml.Name `xml:",any"`
}

type bucketDefaultRetentionRule struct {
	Retention []struct {
		Modes []retentionXMLText `xml:"Mode"`
		Days  []retentionXMLText `xml:"Days"`
		Years []retentionXMLText `xml:"Years"`
		Other []xml.Name         `xml:",any"`
		Text  string             `xml:",chardata"`
	} `xml:"DefaultRetention"`
	Other []xml.Name `xml:",any"`
	Text  string     `xml:",chardata"`
}

func decodeBucketObjectLock(body io.Reader) (provider.BucketRetention, error) {
	return decodeObjectRetention(body, "ObjectLockConfiguration", "ObjectLockEnabled")
}

func decodeOSSObjectWorm(body io.Reader) (provider.BucketRetention, error) {
	return decodeObjectRetention(body, "ObjectWormConfiguration", "ObjectWormEnabled")
}

func decodeObjectRetention(body io.Reader, root, enablement string) (provider.BucketRetention, error) {
	var document struct {
		XMLName xml.Name
		Rules   []bucketDefaultRetentionRule `xml:"Rule"`
		Fields  []retentionXMLText           `xml:",any"`
		Text    string                       `xml:",chardata"`
	}
	if err := decodeObjectStorageXML(body, &document, 16<<10, false); err != nil {
		return provider.BucketRetention{}, err
	}
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if document.XMLName.Local != root || !retentionValueEquals(document.Fields, "Enabled") ||
		document.Fields[0].XMLName.Local != enablement || len(document.Rules) > 1 || strings.TrimSpace(document.Text) != "" {
		return provider.BucketRetention{}, invalid
	}
	rules := document.Rules
	result := provider.BucketRetention{State: provider.BucketRetentionObjectLock}
	if len(rules) == 0 {
		return result, nil
	}
	rule := rules[0]
	if len(rule.Other) != 0 || strings.TrimSpace(rule.Text) != "" || len(rule.Retention) > 1 {
		return provider.BucketRetention{}, invalid
	}
	if len(rule.Retention) == 0 {
		return result, nil
	}
	retention := rule.Retention[0]
	if len(retention.Other) != 0 || strings.TrimSpace(retention.Text) != "" {
		return provider.BucketRetention{}, invalid
	}
	if len(retention.Modes) == 0 && len(retention.Days) == 0 && len(retention.Years) == 0 {
		return result, nil
	}
	if !retentionValueEquals(retention.Modes, "COMPLIANCE") || len(retention.Days)+len(retention.Years) != 1 {
		return provider.BucketRetention{}, invalid
	}
	result.Period, result.Unit = retentionPeriod(retention.Days), "days"
	if len(retention.Years) != 0 {
		result.Period, result.Unit = retentionPeriod(retention.Years), "years"
	}
	if !result.Valid() {
		return provider.BucketRetention{}, invalid
	}
	return result, nil
}

func decodeOSSBucketWorm(body io.Reader) (provider.BucketRetention, error) {
	var document struct {
		XMLName xml.Name           `xml:"WormConfiguration"`
		States  []retentionXMLText `xml:"State"`
		Days    []retentionXMLText `xml:"RetentionPeriodInDays"`
		IDs     []retentionXMLText `xml:"WormId"`
		Dates   []retentionXMLText `xml:"CreationDate"`
		Other   []xml.Name         `xml:",any"`
		Text    string             `xml:",chardata"`
	}
	if err := decodeObjectStorageXML(body, &document, 16<<10, false); err != nil {
		return provider.BucketRetention{}, err
	}
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if len(document.Other) != 0 || strings.TrimSpace(document.Text) != "" {
		return provider.BucketRetention{}, invalid
	}
	result := provider.BucketRetention{Period: retentionPeriod(document.Days), Unit: "days"}
	switch {
	case retentionValueEquals(document.States, "InProgress"):
		result.State = provider.BucketRetentionInProgress
	case retentionValueEquals(document.States, "Locked"):
		result.State = provider.BucketRetentionLocked
	default:
		return provider.BucketRetention{}, invalid
	}
	if !result.Valid() {
		return provider.BucketRetention{}, invalid
	}
	return result, nil
}

func retentionValueEquals(fields []retentionXMLText, value string) bool {
	return len(fields) == 1 && len(fields[0].Children) == 0 && fields[0].Value == value
}

func retentionPeriod(fields []retentionXMLText) int {
	if len(fields) != 1 || len(fields[0].Children) != 0 {
		return 0
	}
	value, err := strconv.ParseUint(fields[0].Value, 10, 16)
	if err != nil {
		return 0
	}
	return int(value)
}
