package routers

import (
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/podmonitor"
)

func localObservationHints(hints map[string]openapi.Op, accountOp func(string, string, string, bool) openapi.Op) {
	localruntime.OpenAPIHints(hints, accountOp)
	podmonitor.OpenAPIHints(hints, accountOp)
}
