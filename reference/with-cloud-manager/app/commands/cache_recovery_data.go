package commands

import (
	"bytes"
	"errors"
	"io"
	"strconv"
	"unicode"

	"with-cloud-manager/app/models"
)

const maxCacheRecoveryValue = 64 << 10

func ValidCacheRecoveryDataCommand(args []string) bool {
	return ValidDatabaseRecoveryDataCommand(args) || (len(args) == 2 && args[0] == "markers") || (len(args) == 3 && args[0] == "sample")
}

func RunCacheRecoveryData(args []string, input io.Reader, output io.Writer) error {
	if !ValidCacheRecoveryDataCommand(args) {
		return errors.New("usage: cache-recovery-data {sample RUN_ID KEY,baseline RUN_ID,markers RUN_ID,attest}")
	}
	switch args[0] {
	case "sample":
		return captureCacheRecoverySample(args[1], args[2], input, output)
	case "markers":
		data, err := readRecoveryDataInput(input, models.RecoveryDataMaxSize)
		if err != nil {
			return err
		}
		digest, err := models.CacheRecoveryMarkerDigest(bytes.NewReader(data), args[1])
		if err != nil {
			return err
		}
		_, err = io.WriteString(output, digest+"\n")
		return err
	default:
		return runRecoveryData(models.CacheRecoveryData, args, input, output)
	}
}

func captureCacheRecoverySample(runID, key string, input io.Reader, output io.Writer) error {
	data, err := readRecoveryDataInput(input, maxCacheRecoveryValue*5+3)
	if err != nil {
		return err
	}
	reply := bytes.TrimSpace(data)
	missing := bytes.Equal(reply, []byte("null"))
	var value string
	if !missing {
		if len(reply) == 0 || reply[0] != '"' || bytes.IndexFunc(reply, func(r rune) bool { return r > unicode.MaxASCII }) >= 0 {
			return errors.New("cache recovery sample requires one ASCII-safe quoted Redis GET reply")
		}
		value, err = unquoteRedisCLIReply(reply)
		if err != nil || len(value) > maxCacheRecoveryValue {
			return errors.New("invalid or oversized quoted Redis GET reply")
		}
	}
	line, err := models.CacheRecoverySampleLine(runID, key, []byte(value), !missing)
	if err != nil {
		return err
	}
	_, err = io.WriteString(output, line)
	return err
}

func unquoteRedisCLIReply(reply []byte) (string, error) {
	quoted := make([]byte, 0, len(reply))
	for i := 0; i < len(reply); i++ {
		quoted = append(quoted, reply[i])
		// redis-cli --quoted-json doubles the backslashes in Redis's byte-quoted reply.
		if reply[i] == '\\' {
			i++
			if i == len(reply) || reply[i] != '\\' {
				return "", errors.New("invalid redis-cli quoted reply escape")
			}
		}
	}
	return strconv.Unquote(string(quoted))
}
