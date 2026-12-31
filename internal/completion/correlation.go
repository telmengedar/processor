package completion

import "context"

type correlationKey struct{}

// WithCorrelation returns a context whose model requests carry id as their correlation value.
func WithCorrelation(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, correlationKey{}, id)
}

// Correlation is the correlation value ctx carries, empty when it carries none.
func Correlation(ctx context.Context) string {
	id, _ := ctx.Value(correlationKey{}).(string)
	return id
}
