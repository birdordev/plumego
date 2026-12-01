package commands

import (
	"iter"
	"net/http"
	"net/url"
)

const (
	isolationOwn           = "own"
	isolationForeignToken  = "foreign_token"
	isolationForeignObject = "foreign_object"
)

type projectIsolationProbe struct {
	scope      projectIsolationScope
	check      projectIsolationCheck
	kind       string
	status     int
	tokenIndex int
}

func projectIsolationProbes(base *url.URL, manifest projectIsolationManifest) iter.Seq[projectIsolationProbe] {
	return func(yield func(projectIsolationProbe) bool) {
		for index, target := range manifest.Targets {
			project := base.JoinPath("v1", "tenants", url.PathEscape(target.Tenant), "projects", url.PathEscape(target.Project))
			other := manifest.Targets[1-index]
			for _, check := range projectIsolationChecks(project, target, other) {
				if !yield(projectIsolationProbe{target, check, isolationOwn, http.StatusOK, index}) ||
					!yield(projectIsolationProbe{target, check, isolationForeignToken, http.StatusForbidden, 1 - index}) {
					return
				}
			}
			for _, check := range projectIsolationChecks(project, other, target) {
				if check.member && !yield(projectIsolationProbe{target, check, isolationForeignObject, http.StatusForbidden, index}) {
					return
				}
			}
		}
	}
}
