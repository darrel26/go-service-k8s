package server

import (
	"net/http"

	"github.com/darrel26/go-service-k8s/internal/handler"
)

// NewRouter registers all HTTP routes and returns the mux.
func NewRouter() *http.ServeMux {
	mux := http.NewServeMux()
	rt := &Router{mux: mux}

	Handle(rt, "/healthz", handler.Health)

	return mux
}
