package delivery

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestFilePublishPreservesExistingFilesAndConfinesRoot(t *testing.T) {
	root, specs := t.TempDir(), t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(specs, "artifact")
	writeGatewayFile(t, source, []byte("initial content"))
	profile := FilesProfile{Name: "reports", Version: "v1", Root: root, Destination: "report-v1.html", Source: source}
	p := filepath.Join(specs, "site.json")
	save := func() {
		data, err := json.Marshal(profile)
		if err != nil {
			t.Fatal(err)
		}
		writeGatewayFile(t, p, data)
	}
	save()
	plan, err := PlanFilePublish(p)
	if err != nil {
		t.Fatal(err)
	}
	allow := func(context.Context) error { return nil }
	if ready, write := PublishSiteFile(t.Context(), p, plan, true, nil); ready || write {
		t.Fatal("missing authorization accepted")
	}
	writeGatewayFile(t, source, []byte("unapproved"))
	if ready, write := PublishSiteFile(t.Context(), p, plan, true, allow); ready || write {
		t.Fatal("modified artifact accepted")
	}
	writeGatewayFile(t, source, []byte("initial content"))
	if ready, write := PublishSiteFile(t.Context(), p, plan, true, allow); !ready || !write {
		t.Fatal("approved publication failed")
	}
	if ready, write := PublishSiteFile(t.Context(), p, plan, false, nil); !ready || write {
		t.Fatal("lost receipt did not reconcile read-only")
	}
	if _, err := PlanFilePublish(p); err == nil {
		t.Fatal("replacement of an existing file accepted")
	}
	alias := filepath.Join(root, "login")
	if err := os.Symlink(specs, alias); err != nil {
		t.Fatal(err)
	}
	profile.Destination = "login/outside.html"
	save()
	if _, err := PlanFilePublish(p); err == nil {
		t.Fatal("publication through a directory symlink accepted")
	}
	files, err := ListSiteFiles(t.Context(), p)
	if err != nil || len(files) != 1 || files[0].Path != "report-v1.html" {
		t.Fatalf("incorrect bounded file listing: %+v %v", files, err)
	}
}
