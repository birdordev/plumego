package app

import (
	"net/http"

	"with-ai/internal/handler"
)

// RegisterRoutes wires all HTTP routes for the with-ai demo.
func (a *App) RegisterRoutes() error {
	ai := handler.NewAIHandler(a.Core.Logger())

	if err := a.Core.Post("/api/ai/order-summary", handler.NewSummary(20)); err != nil {
		return err
	}
	if err := a.Core.Post("/api/chat", http.HandlerFunc(ai.Chat)); err != nil {
		return err
	}
	return a.Core.Get("/api/ai/status", http.HandlerFunc(ai.Status))
}
