package lib

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/darrel26/go-service-k8s/internal/entity"
	"go.opentelemetry.io/otel/trace"
)

// Wrap turns a typed handler into an http.HandlerFunc. It binds the request
// into Req, calls fn, and writes the result as entity.Response in JSON.
//
// An *HTTPError sets the status code and the message. Any other error becomes
// a 500 with a generic message, and the original error is written to the log.
func Wrap[Req any, Res any](fn func(r *http.Request, req Req) (Res, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {

		ctx := context.WithValue(r.Context(), ContextKeyPath, r.URL.RequestURI())
		r = r.WithContext(ctx)

		resp := entity.Response{
			TraceID:   traceID(ctx),
			Timestamp: time.Now().Format(time.RFC3339),
			Messages:  "success",
		}

		status := http.StatusOK
		var req Req
		var data Res

		err := Bind(r, &req)
		if err == nil {
			data, err = fn(r, req)
		}

		if err != nil {
			status, resp.Messages = errorStatus(err)
		} else {
			resp.Data = data
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if err := json.NewEncoder(w).Encode(resp); err != nil {
			log.Printf("encode response: %v", err)
		}
	}
}

// errorStatus returns the status code and envelope message for err.
func errorStatus(err error) (int, string) {
	if err, ok := errors.AsType[*HTTPError](err); ok != false {
		return err.Code, err.Message
	}
	log.Printf("handler error: %v", err)
	return http.StatusInternalServerError, "internal server error"
}

// traceID returns the trace ID from the context, or an empty string when no
// span is active.
func traceID(ctx context.Context) string {
	sc := trace.SpanContextFromContext(ctx)
	if !sc.HasTraceID() {
		return ""
	}
	return sc.TraceID().String()
}
