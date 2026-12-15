package delivery

import (
	"context"
	"os"
)

// NativeLNMPReleaseEvidence 记录实际通过就绪检查的版本和运行代次摘要。
type NativeLNMPReleaseEvidence struct {
	Version         string `json:"version"`
	ArtifactSHA256  string `json:"artifact_sha256"`
	RuntimeSHA256   string `json:"runtime_sha256"`
	NginxRevision   string `json:"nginx_revision,omitempty"`
	ObservationOnly bool   `json:"observation_only,omitempty"`
}

func (r nativeLNMPRelease) evidence(ctx context.Context, units *os.Root, artifact string, observe bool) (*NativeLNMPReleaseEvidence, error) {
	invocations, err := r.verifyActiveInvocations(ctx, units)
	if err != nil {
		return nil, err
	}
	runtime, err := nativeLNMPBootBaseline(invocations)
	if err != nil {
		return nil, err
	}
	evidence := NativeLNMPReleaseEvidence{
		Version: r.site.Version, ArtifactSHA256: artifact, RuntimeSHA256: runtime, ObservationOnly: observe,
	}
	if r.site.NginxReload {
		evidence.NginxRevision = r.site.nginxRevision()
	}
	return &evidence, nil
}
