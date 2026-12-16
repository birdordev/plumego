package delivery

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const appLabel = "dev.plumego.cloud-manager.application"
const ComposeVersionProbeLabel = "dev.plumego.cloud-manager.version-probe"
const ComposeApplicationVersionLabel = "dev.plumego.cloud-manager.application-version"
const credentialsDirectory = "/run/site-credentials"

const staticServer = `from http.server import BaseHTTPRequestHandler, HTTPServer
from html import escape
from os import environ

class Site(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/readyz":
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b"ready\n")
        elif self.path == "/":
            self.send_response(200)
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.end_headers()
            title = escape(environ["SITE_TITLE"])
            self.wfile.write(("<!doctype html><meta charset=utf-8><title>" + title + "</title><h1>" + title + "</h1>").encode())
        else:
            self.send_error(404)

HTTPServer(("0.0.0.0", int(environ["SITE_PORT"])), Site).serve_forever()
`

type ComposeBundle struct {
	Application Application   `json:"application"`
	Target      ComposeTarget `json:"target"`
	Profile     string        `json:"profile"`
	SHA256      string        `json:"compose_sha256"`
}

type volumeMount struct {
	Type     string `json:"type"`
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

func composeSpec(app Application, target ComposeTarget) ([]byte, error) {
	env := map[string]string{}
	labels := map[string]string{appLabel: app.Name, ComposeApplicationVersionLabel: app.Version}
	if app.ReadinessVersion != "" {
		labels[ComposeVersionProbeLabel] = app.ReadinessVersion + ":" + app.HealthPath
	}
	web := map[string]any{
		"image": app.Image, "restart": "unless-stopped",
		"security_opt": []string{"no-new-privileges:true"},
		"cap_drop":     []string{"ALL"},
		"ports":        []map[string]any{{"host_ip": "127.0.0.1", "target": app.Port, "published": strconv.Itoa(target.Port), "protocol": "tcp"}},
		"labels":       labels,
	}
	if app.Template == "static-site" {
		web["command"] = []string{"python", "-u", "-c", staticServer}
		web["read_only"] = true
		env["SITE_TITLE"], env["SITE_PORT"] = app.Title, strconv.Itoa(app.Port)
		env["PYTHONDONTWRITEBYTECODE"] = "1"
	}
	model := map[string]any{"name": app.Name}
	services := map[string]any{"web": web}
	model["services"] = services
	if app.Template == "lnmp" {
		return renderLNMP(app, model, services, web)
	}
	if db := app.Database; db != nil {
		passwordPath := credentialsDirectory + "/password"
		env["DB_HOST"], env["DB_PORT"], env["DB_NAME"], env["DB_USER"], env["DB_PASSWORD_FILE"] = "database", "5432", db.Name, db.User, passwordPath
		secretMount := volumeMount{"volume", "credentials", credentialsDirectory, true}
		web["volumes"] = []volumeMount{secretMount}
		web["depends_on"] = map[string]any{"database": map[string]string{"condition": "service_healthy"}}
		services["database"] = map[string]any{
			"image": db.Image, "restart": "unless-stopped", "security_opt": []string{"no-new-privileges:true"},
			"labels":      map[string]string{appLabel: app.Name, ComposeApplicationVersionLabel: app.Version},
			"environment": map[string]string{"POSTGRES_DB": db.Name, "POSTGRES_USER": db.User, "POSTGRES_PASSWORD_FILE": passwordPath},
			"volumes":     []volumeMount{{"volume", "database", "/var/lib/postgresql/data", false}, secretMount},
			"healthcheck": map[string]any{"test": []string{"CMD", "pg_isready", "-h", "127.0.0.1", "-d", db.Name, "-U", db.User},
				"interval": "2s", "timeout": "2s", "retries": 15},
		}
		model["volumes"] = map[string]any{"database": map[string]string{"name": app.Name + "-database"},
			"credentials": map[string]any{"name": db.Credentials, "external": true}}
	}
	if len(env) > 0 {
		web["environment"] = env
	}
	applyComposeTuning(app.Tuning, services)
	return json.MarshalIndent(model, "", "  ")
}

func PrepareCompose(app Application, target ComposeTarget, root string) (ComposeBundle, error) {
	bundle, files, err := prepareComposeBundle(app, target, root)
	if err != nil {
		return ComposeBundle{}, err
	}
	if err := publishBundle(root, filepath.Dir(bundle.Profile), files); err != nil {
		return ComposeBundle{}, err
	}
	return bundle, nil
}

func prepareComposeBundle(app Application, target ComposeTarget, root string) (ComposeBundle, map[string][]byte, error) {
	var bundle ComposeBundle
	if err := app.Validate(); err != nil {
		return bundle, nil, err
	}
	if err := target.Validate(); err != nil {
		return bundle, nil, err
	}
	if err := privateDirectory(root); err != nil {
		return bundle, nil, err
	}
	slug := app.Name + "--" + app.Version
	dir := filepath.Join(root, slug)
	compose, err := composeSpec(app, target)
	if err != nil {
		return bundle, nil, err
	}
	bundle = ComposeBundle{Application: app, Target: target, Profile: filepath.Join(dir, "profile.json"), SHA256: sum(compose)}
	profile, err := composeProfile(app, target, dir)
	if err != nil {
		return bundle, nil, err
	}

	meta, err := json.Marshal(bundle)
	if err != nil {
		return bundle, nil, err
	}
	files := map[string][]byte{"profile.json": profile, "compose.json": compose, "empty.env": {}, "bundle.json": meta}
	return bundle, files, nil
}

func publishBundle(root, path string, files map[string][]byte) (retErr error) {
	if _, err := os.Lstat(path); err == nil {
		return compareBundle(path, files)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	stage, err := os.MkdirTemp(root, ".delivery-")
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	for name, data := range files {
		if err := writeBundleFile(filepath.Join(stage, name), data); err != nil {
			return err
		}
	}
	if err := syncDeliveryDirectory(stage); err != nil {
		return err
	}
	// 硬链接保留提交记录，防止并行准备覆盖已批准目录。
	lock := path + ".lock"
	if err := os.Link(filepath.Join(stage, "bundle.json"), lock); err != nil {
		if errors.Is(err, os.ErrExist) {
			return compareBundle(path, files)
		}
		return err
	}
	defer func() { retErr = errors.Join(retErr, os.Remove(lock)) }()
	if _, err := os.Lstat(path); err == nil {
		return compareBundle(path, files)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(stage, path); err != nil {
		return err
	}
	return syncDeliveryDirectory(root)
}

func writeBundleFile(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return errors.Join(err, file.Close())
	}
	return errors.Join(file.Sync(), file.Close())
}

func syncDeliveryDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func compareBundle(dir string, files map[string][]byte) error {
	if err := privateDirectory(dir); err != nil {
		return err
	}
	for file, expected := range files {
		data, err := readPrivate(filepath.Join(dir, file), int64(len(expected)))
		if err != nil || !bytes.Equal(data, expected) {
			return errors.New("version directory already exists with different contents")
		}
	}
	return nil
}

func readPrivate(path string, limit int64) (_ []byte, retErr error) {
	if !safeAbsolute(path) {
		return nil, errors.New("absolute protected file path required")
	}
	meta, err := os.Lstat(path)
	if err != nil || !meta.Mode().IsRegular() || meta.Mode().Perm()&0077 != 0 || meta.Size() > limit {
		return nil, errors.New("file must be an owner-only regular file within bounds")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := f.Close(); err != nil {
			retErr = errors.Join(retErr, errors.New("cannot close protected file"))
		}
	}()
	current, err := f.Stat()
	if err != nil || !os.SameFile(meta, current) {
		return nil, errors.New("file identity changed")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("cannot read protected file")
	}
	return data, nil
}

func DecodeFile(path string, dst any) error {
	data, err := readPrivate(path, 64<<10)
	if err != nil {
		return err
	}
	return decodeSiteJSON(data, dst)
}

func decodeSiteJSON(data []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		return fmt.Errorf("invalid site-delivery JSON")
	}
	return nil
}

func ReadComposeBundle(path string) (ComposeBundle, error) {
	var b ComposeBundle
	if err := DecodeFile(path, &b); err != nil {
		return b, err
	}
	if b.Application.Validate() != nil || b.Target.Validate() != nil || filepath.Dir(b.Profile) != filepath.Dir(path) ||
		filepath.Base(b.Profile) != "profile.json" || filepath.Base(path) != "bundle.json" {
		return b, errors.New("invalid bundle metadata")
	}
	dir := filepath.Dir(path)
	if err := privateDirectory(dir); err != nil {
		return b, err
	}
	profile, err := composeProfile(b.Application, b.Target, dir)
	if err != nil {
		return b, err
	}
	if err := compareBundle(dir, map[string][]byte{"profile.json": profile, "empty.env": {}}); err != nil {
		return b, err
	}

	raw, err := readPrivate(filepath.Join(dir, "compose.json"), 512<<10)
	if err != nil || sum(raw) != b.SHA256 {
		return b, errors.New("compose bundle checksum mismatch")
	}
	expected, err := composeSpec(b.Application, b.Target)
	if err != nil || strings.TrimSpace(string(expected)) != strings.TrimSpace(string(raw)) {
		return b, errors.New("compose bundle differs from its declared application and target")
	}
	return b, nil
}

func composeProfile(app Application, target ComposeTarget, dir string) ([]byte, error) {
	fields := map[string]string{
		"binary": target.Binary, "socket": target.Socket, "engine_id": target.EngineID, "directory": dir,
		"project": app.Name, "version": app.Version, "file": filepath.Join(dir, "compose.json"), "environment": filepath.Join(dir, "empty.env"),
	}
	if target.Runtime == "podman" {
		fields["runtime"] = target.Runtime
	}
	return json.Marshal(fields)
}
