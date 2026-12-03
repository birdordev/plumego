package kubernetes

import (
	"context"
	"errors"

	"with-cloud-manager/internal/provider"
)

func (c *Client) authorizeWorkloadDispatch(ctx context.Context, dispatch provider.WorkloadDispatch) error {
	if dispatch.KubernetesVersion != "" {
		if _, err := c.matchWorkloadGitVersion(ctx, dispatch.KubernetesVersion); err != nil {
			// 版本查询发生在写请求发送之前。查询失败可以明确记为无写入。
			return errors.Join(&provider.Failure{Kind: provider.PreconditionFailed}, err)
		}
	}
	if dispatch.BeforeWrite != nil {
		return dispatch.BeforeWrite(ctx)
	}
	return nil
}

func (c *Client) matchWorkloadGitVersion(ctx context.Context, expected string) (string, error) {
	version, err := c.readGitVersion(ctx)
	if err != nil {
		return "", err
	}
	if version != expected {
		return "", &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return version, nil
}
