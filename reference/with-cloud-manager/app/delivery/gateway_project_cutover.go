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

type gatewayRollbackRecorder func(previousSHA string, verified bool) error

// ExecuteProjectCutover 在网关回退前和读回确认后分别记录现场证据。
func (g *Gateway) ExecuteProjectCutover(ctx context.Context, approved GatewayIntent, authorize func(context.Context) error, record func(string, bool) error) (bool, bool, error) {
	if g.profile.Retirement != nil || approved.ProjectOriginsSHA256 == "" || record == nil {
		return false, false, ErrGatewayReleaseIneligible
	}
	return g.applyRoutesWithUnits(ctx, approved, true, authorize, nil, record)
}

// ObserveProjectCutoverRollback 只读确认待核对的回退已恢复本次审批的路由。
func (g *Gateway) ObserveProjectCutoverRollback(ctx context.Context, approved GatewayIntent, previousSHA string) error {
	if approved.ProjectOriginsSHA256 == "" || !hexDigestPattern.MatchString(previousSHA) ||
		g.withProjectOrigins(approved.BaselineSHA256, approved.ProjectOriginsSHA256) != approved {
		return ErrGatewayReleaseIneligible
	}
	current, etag, err := g.current(ctx)
	if err != nil || sum([]byte(etag)) != approved.BaselineSHA256 || sum(current) != previousSHA {
		return errors.Join(ErrGatewayReleaseIneligible, err)
	}
	return nil
}

func (g *Gateway) revertProjectCutover(ctx context.Context, before []byte, expectedETag string, failure error, record gatewayRollbackRecorder) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
	defer cancel()
	current, etag, err := g.current(ctx)
	if err != nil || etag != expectedETag || !bytes.Equal(current, g.routes) {
		return restorePhase("cutover_rollback", errors.Join(failure, ErrGatewayReleaseIneligible, err))
	}
	previousSHA := sum(before)
	var journalErr error
	if record != nil {
		journalErr = restorePhase("rollback_journal", record(previousSHA, false))
	}
	_, _, patchErr := g.request(ctx, http.MethodPatch, etag, before)
	observed, _, readErr := g.current(ctx)
	if readErr != nil || !bytes.Equal(observed, before) {
		return restorePhase("cutover_rollback", errors.Join(failure, ErrGatewayReleaseIneligible, journalErr, patchErr, readErr))
	}
	if record != nil && journalErr == nil {
		journalErr = restorePhase("rollback_journal", record(previousSHA, true))
	}
	return restorePhase("cutover_rollback", errors.Join(ErrGatewayProjectCutoverReverted, failure, journalErr, patchErr))
}
