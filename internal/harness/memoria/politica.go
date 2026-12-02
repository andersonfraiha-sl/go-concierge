package memoria

import "context"

type chavePolitica struct{}

func ComPolitica(ctx context.Context, politica string) context.Context {
	return context.WithValue(ctx, chavePolitica{}, politica)
}

func Politica(ctx context.Context) (string, bool) {
	p, ok := ctx.Value(chavePolitica{}).(string)
	return p, ok
}
