package cloud

import (
	"context"
	"errors"
	"io"
	"time"

	"with-cloud-manager/internal/operations"
)

func (c *ResizeReceiptCapture) Run(ctx context.Context, read func(context.Context) (operations.Operation, error),
	run func(context.Context) error, output io.Writer) (retErr error) {
	ctx, cancel := context.WithDeadline(ctx, c.target.Until)
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	var settled operations.Operation
	joined := false
	defer func() {
		cancel()
		if !joined {
			timer := time.NewTimer(8 * time.Second)
			defer timer.Stop()
			select {
			case err := <-done:
				retErr = errors.Join(retErr, err)
			case <-timer.C:
				retErr = errors.Join(retErr, errors.New("resize witness worker did not stop"))
			}
		}
		if retErr == nil {
			retErr = c.WriteTrace(settled, output)
		}
	}()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-done:
			joined = true
			return errors.Join(errors.New("resize witness worker stopped before settlement"), err)
		case <-ticker.C:
			poll, stop := context.WithTimeout(ctx, 5*time.Second)
			op, err := read(poll)
			stop()
			if err != nil || !c.matchesOperation(op) {
				return errors.New("could not verify the witnessed resize operation")
			}
			switch op.Status {
			case "succeeded":
				settled = op
				return ctx.Err()
			case "failed", "needs_review", "awaiting_approval":
				return errors.New("resize did not settle successfully in the witness window")
			}
		}
	}
}
