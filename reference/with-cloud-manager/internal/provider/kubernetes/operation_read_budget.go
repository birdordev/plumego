package kubernetes

import "context"

// SetReadBudget binds a worker claim before the client makes its first request.
func (c *ScaleClient) SetReadBudget(beforeRead func(context.Context, bool) error) {
	setOperationReadBudget(c.reader, c.writer, beforeRead)
}

func (c *WorkloadRestartClient) SetReadBudget(beforeRead func(context.Context, bool) error) {
	setOperationReadBudget(c.reader, c.writer, beforeRead)
}

func (c *NodeSchedulingClient) SetReadBudget(beforeRead func(context.Context, bool) error) {
	setOperationReadBudget(c.reader, c.writer, beforeRead)
}

func (c *PodEvictionClient) SetReadBudget(beforeRead func(context.Context, bool) error) {
	setOperationReadBudget(c.reader.Client, c.writer, beforeRead)
}

func setOperationReadBudget(reader, writer *Client, beforeRead func(context.Context, bool) error) {
	reader.beforeRead = beforeRead
	if writer != nil {
		writer.beforeRead = beforeRead
	}
}
