package delivery

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
)

func TestVerifyPVCRecoveryArchive(t *testing.T) {
	type entry struct {
		name string
		kind byte
		body string
	}
	dir := entry{name: "app", kind: tar.TypeDir}
	sample := entry{name: "app/sample.txt", kind: tar.TypeReg, body: "application proof"}
	other := entry{name: "other", kind: tar.TypeReg, body: "other payload"}
	for _, tc := range []struct {
		name    string
		entries []entry
		corrupt bool
		valid   bool
	}{
		{name: "complete", entries: []entry{dir, sample, other}, valid: true},
		{name: "sample absent", entries: []entry{dir, other}},
		{name: "sample mismatch", entries: []entry{dir, {name: sample.name, kind: tar.TypeReg, body: "altered"}}},
		{name: "sample too large", entries: []entry{dir, {name: sample.name, kind: tar.TypeReg, body: strings.Repeat("x", pvcRecoverySampleLimit+1)}}},
		{name: "duplicate", entries: []entry{dir, sample, sample}},
		{name: "missing parent", entries: []entry{sample}},
		{name: "symlink", entries: []entry{dir, sample, {name: "link", kind: tar.TypeSymlink}}},
		{name: "corruption after sample", entries: []entry{dir, sample, other}, corrupt: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body bytes.Buffer
			writer := tar.NewWriter(&body)
			for _, file := range tc.entries {
				entry := &tar.Header{Name: file.name, Typeflag: file.kind, Mode: 0600, Size: int64(len(file.body))}
				if file.kind == tar.TypeSymlink {
					entry.Linkname = "app/sample.txt"
				}
				if err := writer.WriteHeader(entry); err != nil {
					t.Fatal(err)
				}
				if file.body != "" {
					if _, err := io.WriteString(writer, file.body); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			data := body.Bytes()
			plan := PVCRecoveryPlan{PayloadBytes: int64(len(data)), PayloadSHA256: sum(data), Sample: sample.name, SampleSHA256: sum([]byte(sample.body))}
			if tc.corrupt {
				offset := bytes.Index(data, []byte(other.body))
				if offset < 0 {
					t.Fatal("test payload not found")
				}
				data[offset] ^= 1
			}
			err := verifyPVCRecoveryArchive(t.Context(), bytes.NewReader(data), plan)
			if (err == nil) != tc.valid {
				t.Fatalf("archive verification returned %v", err)
			}
			if tc.valid {
				cancelled, cancel := context.WithCancel(t.Context())
				cancel()
				if err := verifyPVCRecoveryArchive(cancelled, bytes.NewReader(data), plan); err == nil {
					t.Fatal("cancelled verification succeeded")
				}
			}
		})
	}
}
