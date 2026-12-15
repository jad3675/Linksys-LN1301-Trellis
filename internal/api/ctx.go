package api

import "context"

func contextWithLocal(ctx context.Context) context.Context {
	return context.WithValue(ctx, localKey, true)
}

func isLocal(ctx context.Context) bool {
	v, _ := ctx.Value(localKey).(bool)
	return v
}
