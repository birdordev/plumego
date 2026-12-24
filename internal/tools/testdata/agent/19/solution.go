package orders

import (
	"context"
	"io"
)

func (s Service) Stream(ctx context.Context, w io.Writer, open func(context.Context) <-chan string) error {
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	ch := open(child)
	for {
		select {
		case <-child.Done():
			return child.Err()
		case msg, ok := <-ch:
			if !ok {
				return nil
			}
			if _, err := io.WriteString(w, msg); err != nil {
				return err
			}
		}
	}
}
