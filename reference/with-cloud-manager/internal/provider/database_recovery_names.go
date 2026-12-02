package provider

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxDatabaseRecoveryNames = 32

type DatabaseRecoveryNames []string

func (names *DatabaseRecoveryNames) UnmarshalJSON(data []byte) error {
	var values []string
	if err := json.Unmarshal(data, &values); err != nil {
		return err
	}
	if !DatabaseRecoveryNames(values).valid() {
		return errors.New("invalid database recovery selection")
	}
	*names = values
	return nil
}

func (names DatabaseRecoveryNames) valid() bool {
	if len(names) == 0 || len(names) > MaxDatabaseRecoveryNames {
		return false
	}
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		folded := strings.ToLower(name)
		if _, duplicate := seen[folded]; duplicate || name == "" || name != strings.TrimSpace(name) ||
			!utf8.ValidString(name) || utf8.RuneCountInString(name) > 128 || strings.ContainsFunc(name, unicode.IsControl) {
			return false
		}
		seen[folded] = struct{}{}
	}
	return true
}
