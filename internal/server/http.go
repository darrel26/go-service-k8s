package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"

	"github.com/darrel26/go-service-k8s/internal/config"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

// HTTP adapts net/http to the grace.Server interface.
type HTTP struct {
	srv *http.Server
}

// NewHTTP builds an HTTP server listening on addr.
func NewHTTP(handler http.Handler, cfg *config.HTTP) *HTTP {

	handler = otelhttp.NewHandler(handler, "http.server", otelhttp.WithSpanNameFormatter(
		func(_ string, r *http.Request) string {
			return r.Method + " " + r.URL.Path
		},
	))

	return &HTTP{
		srv: &http.Server{
			Addr:         fmt.Sprintf("%s:%s", cfg.Address, cfg.Port),
			Handler:      handler,
			ReadTimeout:  cfg.ReadTimeout,
			WriteTimeout: cfg.WriteTimeout,
		},
	}
}

func (h *HTTP) Name() string {
	return "http"
}

// Start blocks until the server stops. A stop caused by Shutdown is not an error.
func (h *HTTP) Start() error {
	log.Printf("[http] listening on %s", h.srv.Addr)
	err := h.srv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (h *HTTP) Shutdown(ctx context.Context) error {
	return h.srv.Shutdown(ctx)
}
