package routers

import (
	"net/http"
	"strings"

	"with-cloud-manager/app/models"
)

func projectReadBuildRevision(revision string) func(http.Handler) http.Handler {
	return func(handler http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasPrefix(r.URL.Path, "/v1/tenants/") {
				w.Header().Set(models.BuildRevisionHeader, revision)
			}
			handler.ServeHTTP(w, r)
		})
	}
}
