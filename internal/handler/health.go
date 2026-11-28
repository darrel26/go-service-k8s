package handler

import (
	"net/http"

	"github.com/darrel26/go-service-k8s/internal/entity"
)

// Health returns the service health data. The router adds the response envelope.
func Health(r *http.Request, _ struct{}) (entity.Health, error) {
	return entity.Health{
		Status: "OK",
	}, nil
}
