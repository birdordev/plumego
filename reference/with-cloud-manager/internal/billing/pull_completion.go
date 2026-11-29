package billing

import (
	"context"
	"strings"

	"with-cloud-manager/internal/provider"
)

const maxCompletionBytes = 64 << 10

type pullCompletion struct {
	provider.ObjectMeta
	raw []byte
}

func parseCompletionManifest(raw []byte) (map[string]string, error) {
	if len(raw) == 0 || len(raw) > maxCompletionBytes {
		return nil, ErrPullArchive
	}
	digests := make(map[string]string)
	for line := range strings.SplitSeq(strings.TrimSuffix(string(raw), "\n"), "\n") {
		digest, filename, ok := strings.Cut(strings.TrimSuffix(line, "\r"), " ")
		if !ok || !observationDigest.MatchString(digest) || len(filename) < 2 ||
			(filename[0] != ' ' && filename[0] != '*') || !provider.ValidObjectKey(filename[1:]) || len(digests) >= MaxParts {
			return nil, ErrPullArchive
		}
		key := filename[1:]
		if _, duplicate := digests[key]; duplicate {
			return nil, ErrPullArchive
		}
		digests[key] = digest
	}
	return digests, nil
}

func (p Puller) readCompletion(ctx context.Context, observation pullObservation) (map[string]string, error) {
	marker := observation.completion
	if marker == nil {
		return nil, nil
	}
	raw, err := p.reader.Read(ctx, p.job.CompletionManifest, marker.ObjectMeta, maxCompletionBytes)
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) != marker.Bytes {
		return nil, provider.ErrObjectChanged
	}
	digests, err := parseCompletionManifest(raw)
	if err != nil || len(digests) != len(observation.objects) {
		return nil, ErrPullArchive
	}
	for _, object := range observation.objects {
		digest := digests[object.Key]
		if digest == "" || (object.SHA256 != "" && object.SHA256 != digest) {
			return nil, ErrPullArchive
		}
	}
	marker.raw = raw
	return digests, nil
}
