package orders

import (
	"context"
	"net/http"
)

func (s Service) Drain(ctx context.Context, srv *http.Server) error { return srv.Shutdown(ctx) }
