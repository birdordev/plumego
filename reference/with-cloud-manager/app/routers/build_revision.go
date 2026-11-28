package routers

import (
	"net/http"

	"with-cloud-manager/app/models"
)

func withBuildRevision(revision string, handler http.Handler) http.Handler {
	if revision == "" {
		return handler
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, revision)
		handler.ServeHTTP(w, r)
	})
}
