package lib

import "context"

type ContextKey string

// Register Context Key Here
const (
	ContextKeyPath ContextKey = "path"
)

func GetFromContext[T any](ctx context.Context, key ContextKey) (T, bool) {
	val, ok := ctx.Value(key).(T)
	return val, ok
}
