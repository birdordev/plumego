package delivery

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestStaticPackageIsReproducibleAndBounded(t *testing.T) {
	root := t.TempDir()
	writeGatewayFile(t, filepath.Join(root, "index.html"), []byte("site"))
	writeGatewayFile(t, filepath.Join(root, "style.css"), []byte("body{}"))
	var first, another bytes.Buffer
	if err := PackStaticSite(root, testApp().Image, &first); err != nil {
		t.Fatal(err)
	}
	if err := PackStaticSite(root, testApp().Image, &another); err != nil || !bytes.Equal(first.Bytes(), another.Bytes()) {
		t.Fatal("identical inputs changed the release artifact")
	}
	r := tar.NewReader(&first)
	var names []string
	for {
		header, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, header.Name)
		if header.Name == "Dockerfile" {
			dockerfile, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(dockerfile, []byte(`ENTRYPOINT ["node","/opt/site/serve.cjs"]`)) {
				t.Fatal("static site must start the packaged Node.js service")
			}
		}
	}
	if !slices.Equal(names, []string{"Dockerfile", "serve.cjs", "www/index.html", "www/style.css"}) {
		t.Fatalf("unexpected artifacts: %v", names)
	}
	if err := os.Symlink(filepath.Join(root, "index.html"), filepath.Join(root, "alias.html")); err != nil {
		t.Fatal(err)
	}
	if err := PackStaticSite(root, testApp().Image, io.Discard); err == nil {
		t.Fatal("static source symlink accepted")
	}
}
