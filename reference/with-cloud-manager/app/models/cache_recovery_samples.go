package models

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
)

func CacheRecoverySampleLine(runID, key string, value []byte, present bool) (string, error) {
	if !validRecoveryDataHex(runID, 16) || !recoveryDataRowKey.MatchString(key) {
		return "", errors.New("invalid cache recovery run ID or sample key")
	}
	if !present {
		if !CacheRecoveryData.isMarker(key) {
			return "", errors.New("cache recovery sample key is missing")
		}
		return runID + "|" + key + "|missing\n", nil
	}
	digest := sha256.Sum256(value)
	return runID + "|" + key + "|" + hex.EncodeToString(digest[:]) + "\n", nil
}

func CacheRecoveryMarkerDigest(rows io.Reader, runID string) (string, error) {
	sample, err := CacheRecoveryData.readSample(rows, runID)
	if err != nil {
		return "", err
	}
	digest := sample.cacheMarkerDigest()
	if digest == "" {
		return "", errors.New("cache recovery marker manifest requires at least one present marker and no missing markers")
	}
	return digest, nil
}

func (s recoveryDataSample) cacheMarkerDigest() string {
	if len(s.markers) == 0 {
		return ""
	}
	rows := make([]string, 0, len(s.markers))
	for key, hash := range s.markers {
		if hash == "" {
			return ""
		}
		rows = append(rows, s.runID+"|"+key+"|"+hash)
	}
	return recoverySampleDigest("cache-recovery-markers", rows)
}
