package orders

import (
	"context"
	"errors"
)

func (s Service) Page(ctx context.Context, org string, limit, offset int) ([]int, error) {
	if limit < 1 || limit > 100 || offset < 0 {
		return nil, errors.New("invalid page")
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT id FROM orders WHERE org=? ORDER BY id ASC LIMIT ? OFFSET ?", org, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
