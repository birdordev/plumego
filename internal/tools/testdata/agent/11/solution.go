package orders

import (
	"context"
)

func (s Service) Lookup(ctx context.Context, org string, id int) (string, error) {
	var state string
	err := s.DB.QueryRowContext(ctx, "SELECT state FROM orders WHERE org=? AND id=?", org, id).Scan(&state)
	return state, err
}
