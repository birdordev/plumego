package delivery

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"time"
)

// ErrGatewayProjectCutoverReverted 表示后端切换未通过读回检查，原路由已恢复。
var ErrGatewayProjectCutoverReverted = errors.New("native project gateway cutover reverted")

func GatewayProjectReleaseFingerprint(artifact, baseline, origins string) string {
	if origins == "" {
		return GatewayReleaseIntentFingerprint(artifact, baseline)
	}
	return sum([]byte("plumego-gateway-project-release-v1\x00" + artifact + "\x00" + baseline + "\x00" + origins))
}

func (g *Gateway) withProjectOrigins(baseline, revision string) GatewayIntent {
	intent := g.fingerprint(baseline)
	if revision != "" {
		intent.ProjectOriginsSHA256 = revision
		intent.SHA256 = GatewayProjectReleaseFingerprint(intent.ArtifactSHA256, baseline, revision)
	}
	return intent
}

func (g *Gateway) confirmProjectOrigins(ctx context.Context, revision string, readiness bool) error {
	origins, err := g.projectOrigins(ctx, readiness)
	if err != nil || GatewayProjectOriginsSHA(origins) != revision {
		return restorePhase("project_origin", errors.Join(ErrProjectReleaseIneligible, err))
	}
	return nil
}

func (g *Gateway) revertProjectCutover(ctx context.Context, before []byte, expectedETag string, failure error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
	defer cancel()
	current, etag, err := g.current(ctx)
	if err != nil || etag != expectedETag || !bytes.Equal(current, g.routes) {
		return restorePhase("cutover_rollback", errors.Join(failure, ErrGatewayReleaseIneligible, err))
	}
	_, _, patchErr := g.request(ctx, http.MethodPatch, etag, before)
	observed, _, readErr := g.current(ctx)
	if readErr != nil || !bytes.Equal(observed, before) {
		return restorePhase("cutover_rollback", errors.Join(failure, ErrGatewayReleaseIneligible, patchErr, readErr))
	}
	return restorePhase("cutover_rollback", errors.Join(ErrGatewayProjectCutoverReverted, failure, patchErr))
}
