package kubernetes

import "context"

// SetReadBudget 在客户端首次请求前绑定读取额度和授权检查。
func (c *Client) SetReadBudget(beforeRead func(context.Context, bool) error) {
	c.beforeRead = beforeRead
}

func (c *ScaleClient) SetReadBudget(beforeRead func(context.Context, bool) error) {
	setOperationReadBudget(c.reader, c.writer, beforeRead)
}

func (c *WorkloadRestartClient) SetReadBudget(beforeRead func(context.Context, bool) error) {
	setOperationReadBudget(c.reader, c.writer, beforeRead)
}

func (c *CronJobSuspensionClient) SetReadBudget(beforeRead func(context.Context, bool) error) {
	setOperationReadBudget(c.reader, c.writer, beforeRead)
}

func (c *NodeSchedulingClient) SetReadBudget(beforeRead func(context.Context, bool) error) {
	setOperationReadBudget(c.reader, c.writer, beforeRead)
}

func (c *PodEvictionClient) SetReadBudget(beforeRead func(context.Context, bool) error) {
	setOperationReadBudget(c.reader.Client, c.writer, beforeRead)
}

func setOperationReadBudget(reader, writer *Client, beforeRead func(context.Context, bool) error) {
	reader.SetReadBudget(beforeRead)
	if writer != nil {
		writer.SetReadBudget(beforeRead)
	}
}
