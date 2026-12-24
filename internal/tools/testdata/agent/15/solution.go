package orders

import (
	"context"
)

func (s Service) Session(ctx context.Context, id, org string) (string, error) {
	var actor string
	err := s.DB.QueryRowContext(ctx, "SELECT s.actor FROM sessions s JOIN order_members m ON m.org=s.org AND m.actor=s.actor WHERE s.id=? AND s.org=? AND s.revoked=0", id, org).Scan(&actor)
	return actor, err
}
