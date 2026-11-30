package app

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
)

const maxDatabaseURLBytes = 16 << 10

var errDatabaseURLFile = errors.New("must name a private regular file containing one PostgreSQL connection string")

func databaseURL(getenv func(string) string, variable string) (string, error) {
	value := getenv(variable)
	fileVariable := variable + "_FILE"
	path := getenv(fileVariable)
	if path == "" {
		return value, nil
	}
	if value != "" {
		return "", fmt.Errorf("%s and %s cannot be set together", variable, fileVariable)
	}
	value, err := readDatabaseURLFile(path)
	if err != nil {
		return "", fmt.Errorf("%s %w", fileVariable, err)
	}
	return value, nil
}

func readDatabaseURLFile(path string) (value string, retErr error) {
	info, err := os.Stat(path)
	if err != nil || !privateDatabaseURLFile(info) {
		return "", errDatabaseURLFile
	}
	file, err := os.Open(path)
	if err != nil {
		return "", errDatabaseURLFile
	}
	defer func() {
		if file.Close() != nil {
			value, retErr = "", errDatabaseURLFile
		}
	}()
	opened, err := file.Stat()
	if err != nil || !privateDatabaseURLFile(opened) || !os.SameFile(info, opened) {
		return "", errDatabaseURLFile
	}
	data, err := io.ReadAll(io.LimitReader(file, maxDatabaseURLBytes+1))
	if err != nil || len(data) > maxDatabaseURLBytes {
		return "", errDatabaseURLFile
	}
	value = string(data)
	if strings.HasSuffix(value, "\n") {
		value = strings.TrimSuffix(strings.TrimSuffix(value, "\n"), "\r")
	}
	if strings.TrimSpace(value) == "" || strings.ContainsAny(value, "\r\n\x00") {
		return "", errDatabaseURLFile
	}
	if strings.HasPrefix(value, "postgres://") || strings.HasPrefix(value, "postgresql://") {
		uri, err := url.Parse(value)
		if err != nil {
			return "", errDatabaseURLFile
		}
		if _, err := url.ParseQuery(uri.RawQuery); err != nil {
			return "", errDatabaseURLFile
		}
	}
	return value, nil
}

func privateDatabaseURLFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0 && info.Size() <= maxDatabaseURLBytes
}
