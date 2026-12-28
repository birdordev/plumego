package kvengine

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"
	"unicode/utf8"
)

// JSONSerializer implements Serializer using JSON encoding
type JSONSerializer struct{}

// EncodeWALEntry encodes a WAL entry to JSON format
func (s *JSONSerializer) EncodeWALEntry(entry WALEntry) ([]byte, error) {
	// encoding/json replaces invalid UTF-8, which would change key identity
	// and invalidate the CRC on replay.
	if !utf8.ValidString(entry.Key) {
		return nil, errors.New("invalid UTF-8 in JSON WAL key")
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	// Add newline for proper separation
	return append(data, '\n'), nil
}

// DecodeWALEntry decodes a WAL entry from JSON format
func (s *JSONSerializer) DecodeWALEntry(reader *bufio.Reader) (*WALEntry, error) {
	line, err := readJSONLine(reader)
	if err != nil {
		return nil, err
	}
	var entry WALEntry
	if err := json.Unmarshal(line, &entry); err != nil {
		return nil, err
	}
	return &entry, nil
}

// WriteSnapshotHeader writes the JSON snapshot header
func (s *JSONSerializer) WriteSnapshotHeader(writer io.Writer) error {
	header := map[string]any{
		"magic":   magicNumber,
		"version": version,
		"format":  "json",
		"created": time.Now(),
	}
	return json.NewEncoder(writer).Encode(header)
}

// ReadSnapshotHeader reads and validates the JSON snapshot header
func (s *JSONSerializer) ReadSnapshotHeader(reader io.Reader) error {
	var header struct {
		Magic   uint32
		Version uint32
		Format  SerializationFormat
	}
	if bufReader, ok := reader.(*bufio.Reader); ok {
		line, err := readJSONLine(bufReader)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(line, &header); err != nil {
			return err
		}
	} else if err := json.NewDecoder(reader).Decode(&header); err != nil {
		return err
	}
	if header.Magic != magicNumber || header.Version != version || header.Format != FormatJSON {
		return errors.New("invalid JSON snapshot header")
	}
	return nil
}

// EncodeEntry encodes a snapshot entry to JSON format
func (s *JSONSerializer) EncodeEntry(entry *Entry) ([]byte, error) {
	if !utf8.ValidString(entry.Key) {
		return nil, errors.New("invalid UTF-8 in JSON snapshot key")
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	// Add newline for proper separation
	return append(data, '\n'), nil
}

// DecodeEntry decodes a snapshot entry from JSON format
func (s *JSONSerializer) DecodeEntry(reader *bufio.Reader) (*Entry, error) {
	line, err := readJSONLine(reader)
	if err != nil {
		return nil, err
	}
	var entry Entry
	if err := json.Unmarshal(line, &entry); err != nil {
		return nil, err
	}
	return &entry, nil
}

// Format returns the serialization format
func (s *JSONSerializer) Format() SerializationFormat {
	return FormatJSON
}

func readJSONLine(reader *bufio.Reader) ([]byte, error) {
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			if err == io.EOF && len(line) > 0 {
				trimmed := bytes.TrimSpace(line)
				if len(trimmed) == 0 {
					return nil, io.EOF
				}
				return trimmed, nil
			}
			return nil, err
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		return trimmed, nil
	}
}
