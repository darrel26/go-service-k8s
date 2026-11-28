package server

import (
	"net/http"

	"github.com/darrel26/go-service-k8s/internal/lib"
)

// Router registers routes on a ServeMux.
type Router struct {
	mux *http.ServeMux
}

// Handle registers fn for pattern. Req is the request contract: the request
// body, query parameters, and path values are bound into it before fn runs.
// Res is the response data, wrapped in the response envelope. Use struct{} for
// Req when a route takes no input.
func Handle[Req any, Res any](rt *Router, pattern string, fn func(r *http.Request, req Req) (Res, error)) {
	rt.mux.HandleFunc(pattern, lib.Wrap(fn))
}
