package orders

import (
	"context"
	"errors"
)

func (s Service) Summary(ctx context.Context, org string, call func() error) error {
	if _, err := s.DB.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS budget(org TEXT PRIMARY KEY,n INTEGER)"); err != nil {
		return err
	}
	r, err := s.DB.ExecContext(ctx, "INSERT INTO budget VALUES(?,1) ON CONFLICT(org) DO UPDATE SET n=n+1 WHERE n<2", org)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("budget exhausted")
	}
	return call()
}
