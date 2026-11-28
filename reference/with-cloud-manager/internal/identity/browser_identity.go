package identity

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

func ValidBrowserIdentityValue(value string) bool {
	return value != "" && len(value) <= 256 && utf8.ValidString(value) && !strings.Contains(value, ",") &&
		strings.TrimSpace(value) == value && strings.IndexFunc(value, unicode.IsControl) < 0
}
