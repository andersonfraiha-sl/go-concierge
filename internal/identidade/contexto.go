package identidade

import "context"

func ComoRuntime(ctx context.Context) context.Context {
	return ComProva(ctx, "")
}
