package localruntime

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

type mysqlRoleIdentity struct {
	User string `json:"user"`
	Host string `json:"host"`
}

func readMySQLMandatoryRoles(ctx context.Context, source mysqlInventorySource, database string) (string, []byte, error) {
	if !slices.Contains(source.GrantDatabases, database) {
		return "", nil, ErrConflict
	}
	statement := fmt.Sprintf(`SELECT JSON_OBJECT(
        'server_uuid', @@GLOBAL.server_uuid, 'configuration', @@GLOBAL.mandatory_roles,
        'visible', EXISTS (SELECT 1 FROM information_schema.SCHEMATA WHERE BINARY SCHEMA_NAME=UNHEX('%s'))
    )`, hex.EncodeToString([]byte(database)))
	raw, err := runMySQLRead(ctx, source, statement)
	if err != nil {
		return "", nil, err
	}
	var result struct {
		ServerUUID    string `json:"server_uuid"`
		Configuration string `json:"configuration"`
		Visible       bool   `json:"visible"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || !utf8.Valid(raw) || result.ServerUUID != source.ServerUUID || !result.Visible {
		return "", nil, errObservation
	}
	identities, err := decodeMySQLRoleList(result.Configuration)
	if err != nil {
		return "", nil, err
	}
	encoded, err := json.Marshal(identities)
	return result.Configuration, encoded, err
}

func decodeMySQLRoleList(configuration string) ([]mysqlRoleIdentity, error) {
	roles := make([]mysqlRoleIdentity, 0)
	if strings.TrimSpace(configuration) == "" {
		return roles, nil
	}
	var user, host strings.Builder
	var quote byte
	part := &user
	for i := 0; i <= len(configuration); i++ {
		atEnd := i == len(configuration)
		if !atEnd && quote != 0 {
			if configuration[i] == quote {
				quote = 0
			} else {
				part.WriteByte(configuration[i])
			}
			continue
		}
		if atEnd || configuration[i] == ',' {
			if quote != 0 || user.Len() == 0 || utf8.RuneCountInString(user.String()) > 32 ||
				host.Len() > maxMySQLGrantHostBytes || strings.ContainsRune(user.String(), 0) || strings.ContainsRune(host.String(), 0) {
				return nil, errObservation
			}
			hostName := strings.ToLower(host.String())
			if hostName == "" {
				hostName = "%"
			}
			roles = append(roles, mysqlRoleIdentity{User: user.String(), Host: hostName})
			user.Reset()
			host.Reset()
			part = &user
			continue
		}
		switch c := configuration[i]; c {
		case '\'', '"', '`':
			quote = c
		case '@':
			if part == &host {
				return nil, errObservation
			}
			part = &host
		case ' ':
		default:
			part.WriteByte(c)
		}
	}
	return roles, nil
}
