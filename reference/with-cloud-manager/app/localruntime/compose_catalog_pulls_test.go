package localruntime

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"with-cloud-manager/app/delivery"
)

func TestComposeCatalogImagePullBinding(t *testing.T) {
	const host = "site.example.test:5443"
	primary := host + "/web@sha256:" + strings.Repeat("a", 64)
	database := "other.example.test/data@sha256:" + strings.Repeat("b", 64)
	path := filepath.Join(t.TempDir(), "registry.json")
	entry := composeCatalogEntry{RegistryCredentials: map[string]string{host: path}}
	app := delivery.Application{Image: primary, Database: &delivery.Database{Image: database}}
	if !entry.bindsComposeImages(app) || entry.bindsComposeImages(delivery.Application{Image: database}) {
		t.Fatal("registry binding was not scoped to images from the selected Compose bundle")
	}
	images := []composeCatalogImage{{"database", database}, {"web", primary}, {"worker", primary}}
	approved, err := entry.bindTarget(composeCatalogTarget{}, ComposeProfile{})
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"initial", "rotation"} {
		credential := registryCredential{host, "reader", token}
		writeEngineRegistryCredential(t, path, credential)
		pulls, err := entry.prepareImagePulls(images, []string{"web", "worker"})
		if err != nil || !reflect.DeepEqual(pulls, []composePreparedPull{{primary, path}}) {
			t.Fatal("missing references were not deduplicated and bound to the credential path")
		}
		rotated := registryCredential{host, "reader", token + "-after-authorization"}
		writeEngineRegistryCredential(t, path, rotated)
		header, err := pulls[0].authorization()
		expectedHeader, headerErr := rotated.authorization()
		if err != nil || headerErr != nil || header != expectedHeader {
			t.Fatal("prepared pull did not read the rotated credential")
		}
		recomputed, err := entry.bindTarget(composeCatalogTarget{}, ComposeProfile{})
		if err != nil || recomputed != approved {
			t.Fatal("rotating credentials at the same path invalidated the approved release")
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if header, err := pulls[0].authorization(); header != "" || !errors.Is(err, errRegistryCredential) {
			t.Fatal("prepared pull used credentials withdrawn after authorization")
		}
	}
	writeEngineRegistryCredential(t, path, registryCredential{host, "reader", "current"})
	if pulls, err := entry.prepareImagePulls(images, []string{"database", "web"}); len(pulls) != 0 || !errors.Is(err, errRegistryCredential) {
		t.Fatal("accepted a missing image without a matching credential")
	}
	entry.RegistryCredentials = map[string]string{host: path + ".moved"}
	rebound, err := entry.bindTarget(composeCatalogTarget{}, ComposeProfile{})
	if err != nil || rebound == approved {
		t.Fatal("changing the configured credential file retained the old catalog approval")
	}
}

func TestComposeImagePreparationPreservesApprovedDependencies(t *testing.T) {
	before := composeCatalogDependencies{imageIDs: []string{"kept", ""}, volumes: []string{"volume-before"}}
	for _, tc := range []struct {
		name     string
		current  composeCatalogDependencies
		accepted bool
	}{
		{"prepared", composeCatalogDependencies{imageIDs: []string{"kept", "new"}, volumes: before.volumes}, true},
		{"missing", composeCatalogDependencies{imageIDs: []string{"kept", ""}, volumes: before.volumes}, false},
		{"replaced", composeCatalogDependencies{imageIDs: []string{"changed", "new"}, volumes: before.volumes}, false},
		{"volume changed", composeCatalogDependencies{imageIDs: []string{"kept", "new"}, volumes: []string{"volume-after"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.current.readyAfterPull(before) != tc.accepted {
				t.Fatal("unexpected verification result after preparing the missing images")
			}
		})
	}
}
