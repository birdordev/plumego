package consolehttp

import (
	"embed"
	"errors"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/birdordev/plumego/core"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/identity"
)

//go:embed web/_embedded/index.html
var consolePage []byte

//go:embed web/_embedded/styles.css
var consoleStyles []byte

//go:embed web/_embedded/app.js
var consoleScript []byte

//go:embed web/_embedded/assets
var ConsoleChunks embed.FS

func RegisterConsole(app *core.App, cfg ConsoleConfig, sessions identity.BrowserSessions) error {
	logger := app.Logger()
	return errors.Join(
		app.Use(cfg.apiSession(logger)),
		app.Get("/console", consoleStatic("text/html; charset=utf-8", consolePage, logger)),
		app.Get("/console/styles.css", consoleStatic("text/css; charset=utf-8", consoleStyles, logger)),
		app.Get("/console/app.js", consoleStatic("text/javascript; charset=utf-8", consoleScript, logger)),
		app.Get("/console/assets/*asset", consoleAssetHandler(logger)),
		app.Post("/console/login", cfg.login(sessions, logger)),
		app.Get("/console/session", consoleProfile(sessions, cfg, logger)),
		app.Post("/console/logout", cfg.logout(sessions, logger)),
	)
}

func consoleAssetHandler(logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := router.Param(r, "asset")
		if !fs.ValidPath(name) || path.Base(name) != name || !strings.HasSuffix(name, ".js") {
			http.NotFound(w, r)
			return
		}
		data, err := ConsoleChunks.ReadFile("web/_embedded/assets/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		writeConsoleAsset(w, "text/javascript; charset=utf-8", "public, max-age=31536000, immutable", data, logger)
	})
}

func consoleStatic(media string, content []byte, logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeConsoleAsset(w, media, "no-store", content, logger)
	})
}

func writeConsoleAsset(w http.ResponseWriter, media, cache string, content []byte, logger plumelog.StructuredLogger) {
	w.Header().Set("Content-Type", media)
	w.Header().Set("Cache-Control", cache)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if _, err := w.Write(content); err != nil {
		logger.Warn("console asset write failed", plumelog.Fields{})
	}
}

func ConsoleOpenAPI(hints map[string]openapi.Op) {
	hints["GET /console"] = openapi.Op{Responses: map[string]openapi.Response{"200": {Description: "browser console"}}}
	hints["GET /console/styles.css"] = openapi.Op{Responses: map[string]openapi.Response{"200": {Description: "console styles"}}}
	hints["GET /console/assets/*asset"] = openapi.Op{Responses: map[string]openapi.Response{"200": {Description: "console script chunk with content hash"}, "404": {Description: "static asset not found"}}}
	hints["GET /console/app.js"] = openapi.Op{Responses: map[string]openapi.Response{"200": {Description: "console script"}}}
	hints["POST /console/login"] = openapi.Op{OperationID: "loginCloudConsole", Summary: "Same-origin browser establishes a session through an authenticated OIDC gateway",
		Responses: map[string]openapi.Response{"200": {Description: "local session cookie issued"}, "400": {Description: "invalid tenant or body"},
			"403": {Description: "gateway, origin, or identity not authorized"}, "413": {Description: "body too large"},
			"415": {Description: "wrong media type"}, "503": {Description: "session storage unavailable"}}}
	hints["GET /console/session"] = openapi.Op{OperationID: "getCloudConsoleSession", Security: []openapi.SecurityRequirement{{"consoleSession": {}}},
		Responses: map[string]openapi.Response{"200": {Description: "current tenant, project, and CSRF value"}, "401": {Description: "session missing or expired"}, "503": {Description: "session storage unavailable"}}}
	hints["POST /console/logout"] = openapi.Op{OperationID: "logoutCloudConsole",
		Security: []openapi.SecurityRequirement{{"consoleSession": {}, "consoleCSRF": {}}},
		Responses: map[string]openapi.Response{"200": {Description: "local session revoked"}, "403": {Description: "missing valid session, origin, or CSRF value"},
			"503": {Description: "session storage unavailable"}}}
}
