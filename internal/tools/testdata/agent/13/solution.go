package orders

import (
	"context"
	"encoding/csv"
	"io"
	"strconv"
)

func (s Service) Export(ctx context.Context, out io.Writer, org, actor string) error {
	var role string
	if err := s.DB.QueryRowContext(ctx, "SELECT role FROM order_members WHERE org=? AND actor=?", org, actor).Scan(&role); err != nil {
		return err
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT id,state FROM orders WHERE org=? ORDER BY id", org)
	if err != nil {
		return err
	}
	defer rows.Close()
	w := csv.NewWriter(out)
	if err = w.Write([]string{"id", "state"}); err != nil {
		return err
	}
	for rows.Next() {
		var id int
		var state string
		if err = rows.Scan(&id, &state); err != nil {
			return err
		}
		if err = w.Write([]string{strconv.Itoa(id), state}); err != nil {
			return err
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	w.Flush()
	return w.Error()
}
