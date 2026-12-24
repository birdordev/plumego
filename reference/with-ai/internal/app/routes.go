package app

import (
	"net/http"

	"with-ai/internal/handler"
)

// RegisterRoutes wires all HTTP routes for the with-ai demo.
func (a *App) RegisterRoutes() error {
	ai := handler.NewAIHandler(a.Core.Logger())

	summary, err := handler.TenantSummaries(a.Cfg.SummaryTokens, 20)
	if err != nil {
		return err
	}
	if err := a.Core.Get("/api/ai/order-summary/usage", summary); err != nil {
		return err
	}
	if err := a.Core.Post("/api/ai/order-summary", summary); err != nil {
		return err
	}
	if err := a.Core.Post("/api/chat", http.HandlerFunc(ai.Chat)); err != nil {
		return err
	}
	return a.Core.Get("/api/ai/status", http.HandlerFunc(ai.Status))
}
