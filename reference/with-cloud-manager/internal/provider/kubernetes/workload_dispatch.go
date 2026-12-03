package kubernetes

import (
	"context"
	"errors"

	"with-cloud-manager/internal/provider"
)

func (c *Client) authorizeWorkloadDispatch(ctx context.Context, dispatch provider.WorkloadDispatch) error {
	if dispatch.KubernetesVersion != "" {
		version, err := c.readGitVersion(ctx)
		if err != nil || version != dispatch.KubernetesVersion {
			// 版本查询发生在写请求发送之前。查询失败可以明确记为无写入。
			return errors.Join(&provider.Failure{Kind: provider.PreconditionFailed}, err)
		}
	}
	if dispatch.BeforeWrite != nil {
		return dispatch.BeforeWrite(ctx)
	}
	return nil
}
