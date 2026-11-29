package handler

import (
	"log/slog"
	"net/http"

	"github.com/darrel26/go-service-k8s/internal/entity"
)

// Health returns the service health data. The router adds the response envelope.
func Health(r *http.Request, _ struct{}) (entity.Health, error) {
	slog.InfoContext(r.Context(), "health check triggered!")
	return entity.Health{
		Status: "OK",
	}, nil
}
