package delivery

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	namePattern       = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	versionPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	imagePattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]{0,220}@sha256:[a-f0-9]{64}$`)
	sqlNamePattern    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	identifierPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:-]*$`)
	healthPattern     = regexp.MustCompile(`^/[a-zA-Z0-9/_.-]{1,120}$`)
)

type Template struct {
	Name          string `json:"name"`
	Database      bool   `json:"database"`
	RequiresImage bool   `json:"requires_image"`
}

func Catalog() []Template {
	return []Template{
		{Name: "web", RequiresImage: true},
		{Name: "static-site", RequiresImage: true},
		{Name: "web-postgres", Database: true, RequiresImage: true},
		{Name: "lnmp", Database: true, RequiresImage: true},
	}
}

func ValidPinnedImage(image string) bool { return imagePattern.MatchString(image) }

type Application struct {
	Name             string         `json:"name"`
	Version          string         `json:"version"`
	Template         string         `json:"template"`
	Image            string         `json:"image"`
	Port             int            `json:"port"`
	HealthPath       string         `json:"health_path"`
	ReadinessVersion string         `json:"readiness_version,omitempty"`
	Title            string         `json:"title,omitempty"`
	Database         *Database      `json:"database,omitempty"`
	LNMP             *LNMP          `json:"lnmp,omitempty"`
	Tuning           *ComposeTuning `json:"tuning,omitempty"`
}

type Database struct {
	Image       string `json:"image"`
	Name        string `json:"name"`
	User        string `json:"user"`
	Credentials string `json:"credentials"`
}

type ComposeTarget struct {
	Runtime  string `json:"runtime,omitempty"`
	Binary   string `json:"binary"`
	Socket   string `json:"socket"`
	EngineID string `json:"engine_id"`
	Port     int    `json:"loopback_port"`
}

func (app Application) Validate() error {
	if !namePattern.MatchString(app.Name) || !versionPattern.MatchString(app.Version) || !imagePattern.MatchString(app.Image) ||
		app.Port < 1 || app.Port > 65535 || !healthPattern.MatchString(app.HealthPath) ||
		strings.Contains(app.HealthPath, "//") || strings.Contains(app.HealthPath, "..") {
		return errors.New("invalid application name, version, pinned image, port or health path")
	}
	if app.ReadinessVersion != "" && ((app.Template != "web" && app.Template != "web-postgres") ||
		!versionPattern.MatchString(app.ReadinessVersion) || (!IsComposeRevision(app.Version) && app.ReadinessVersion != app.Version)) {
		return errors.New("version readiness requires the web application version")
	}
	if app.Template != "lnmp" && app.LNMP != nil {
		return errors.New("lnmp settings require the lnmp template")
	}
	if app.Tuning != nil && !app.Tuning.Valid(app.Template) {
		return errors.New("invalid Compose service settings")
	}
	switch app.Template {
	case "static-site":
		if len(app.Title) < 1 || len(app.Title) > 120 || strings.ContainsAny(app.Title, "\r\n\x00$") || app.HealthPath != "/readyz" || app.Database != nil {
			return errors.New("static site requires a title and the /readyz health path")
		}
	case "web":
		if app.Title != "" || app.Database != nil {
			return errors.New("web template accepts no title or database configuration")
		}
	case "web-postgres":
		if app.Title != "" || app.Database == nil || !app.Database.valid() || app.Database.Credentials == app.Name+"-database" {
			return errors.New("invalid PostgreSQL template or site credential reference")
		}
	case "lnmp":
		return validateLNMP(app)
	default:
		return errors.New("unknown delivery template")
	}
	return nil
}

func (db Database) valid() bool {
	return imagePattern.MatchString(db.Image) && sqlNamePattern.MatchString(db.Name) && sqlNamePattern.MatchString(db.User) &&
		(db.Name != "postgres" && db.Name != "template0" && db.Name != "template1") && namePattern.MatchString(db.Credentials)
}

func (t ComposeTarget) Validate() error {
	if !ValidComposeRuntime(t.Runtime) || !safeAbsolute(t.Binary) || !safeAbsolute(t.Socket) ||
		!identifier(t.EngineID) || t.Port < 1024 || t.Port > 65535 {
		return errors.New("invalid Compose binary, engine socket, engine identity or loopback port")
	}
	return nil
}

func ValidComposeRuntime(runtime string) bool {
	return runtime == "" || runtime == "docker" || runtime == "podman"
}

func safeAbsolute(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && len(path) <= 1024 && !strings.ContainsAny(path, "\x00\r\n$")
}

func identifier(id string) bool {
	return len(id) > 0 && len(id) <= 128 && identifierPattern.MatchString(id)
}

func sum(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func privateDirectory(path string) error {
	if !safeAbsolute(path) {
		return errors.New("absolute site directory required")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("site directory must be owner-only")
	}
	return nil
}
