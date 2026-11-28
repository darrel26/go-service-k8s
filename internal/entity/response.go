package entity

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"
)

type Response struct {
	TraceID   string
	Timestamp string // RFC3339
	Messages  string
	Data      any
}

func ResponseOK(ctx context.Context) Response {
	return Response{
		TraceID:   trace.SpanContextFromContext(ctx).TraceID().String(),
		Timestamp: time.Now().Format(time.RFC3339),
		Messages:  "success",
	}
}

func ResponseFAILED(ctx context.Context, error error) Response {
	uuid, _ := uuid.NewRandom()
	return Response{
		TraceID:   uuid.String(),
		Timestamp: time.Now().Format(time.RFC3339),
		Messages:  fmt.Sprintf("err: %v", errors.Unwrap(error)),
	}
}
