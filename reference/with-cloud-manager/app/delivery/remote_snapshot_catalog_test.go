package delivery

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestReadRemoteSnapshotListing(t *testing.T) {
	checksum := strings.Repeat("a", 64)
	data := []byte("nightly/" + checksum + "/manifest.json\nnightly/" + checksum + "/payload\n" +
		"nightly/not-a-digest/manifest.json\nnightly/" + checksum + "/private/manifest.json\n")
	found, err := readRemoteSnapshotListing(data, "")
	if err != nil || len(found) != 1 || found[remoteSnapshotKey{id: "nightly", checksum: checksum}] != (remoteSnapshotObjects{manifest: true, payload: true}) {
		t.Fatalf("unexpected listing: %+v, %v", found, err)
	}
	found, err = readRemoteSnapshotListing([]byte(checksum+"/payload\n"), "nightly")
	if err != nil || len(found) != 1 || found[remoteSnapshotKey{id: "nightly", checksum: checksum}] != (remoteSnapshotObjects{payload: true}) {
		t.Fatalf("unexpected scoped listing: %+v, %v", found, err)
	}
	if _, err := readRemoteSnapshotListing([]byte("invalid,csv\n"), ""); !errors.Is(err, errSnapshotTransfer) {
		t.Fatalf("invalid listing error = %v", err)
	}
	var large strings.Builder
	for index := range maxRemoteSnapshotCandidates + 1 {
		fmt.Fprintf(&large, "nightly/%064x/manifest.json\n", index)
	}
	if _, err := readRemoteSnapshotListing([]byte(large.String()), ""); !errors.Is(err, errRemoteSnapshotCatalogLimit) {
		t.Fatalf("over-limit listing error = %v", err)
	}
}
