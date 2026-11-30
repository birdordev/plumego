package models

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DecodeUniqueJSONObject 解码单个 UTF-8 对象，拒绝未知字段和重复字段。
// 严格模式要求字段名转小写后为 ASCII，并按转小写后的名称判断重复。
func DecodeUniqueJSONObject(data []byte, result any, strictFieldNames bool) bool {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' || !utf8.Valid(data) {
		return false
	}
	shape := json.NewDecoder(bytes.NewReader(data))
	if !UniqueJSONFields(shape, strictFieldNames) {
		return false
	}
	if _, err := shape.Token(); err != io.EOF {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(result) == nil
}

// UniqueJSONFields 读取下一个 JSON 值并检查该值中各对象的字段名是否重复。
func UniqueJSONFields(decoder *json.Decoder, strictFieldNames bool) bool {
	return uniqueJSONFields(decoder, 0, strictFieldNames)
}

func uniqueJSONFields(decoder *json.Decoder, depth int, strictFieldNames bool) bool {
	token, err := decoder.Token()
	if err != nil || depth > 32 {
		return false
	}
	if token != json.Delim('{') && token != json.Delim('[') {
		return true
	}
	var keys map[string]bool
	if token == json.Delim('{') {
		keys = make(map[string]bool)
	}
	for decoder.More() {
		if keys != nil {
			field, err := decoder.Token()
			name, ok := field.(string)
			if err != nil || !ok {
				return false
			}
			if strictFieldNames {
				name = strings.ToLower(name)
				if strings.IndexFunc(name, func(r rune) bool { return r > unicode.MaxASCII }) >= 0 {
					return false
				}
			}
			if keys[name] {
				return false
			}
			keys[name] = true
		}
		if !uniqueJSONFields(decoder, depth+1, strictFieldNames) {
			return false
		}
	}
	_, err = decoder.Token()
	return err == nil
}
