package backup

import (
	"context"

	"gitea.lan/matthew/fog/internal/glass"
)

// step times one stage of a backup as a span of the transaction ctx is
// in, so a slow snapshot says in glass which stage it spent its time in.
// Outside a transaction it costs nothing.
func step(ctx context.Context, name string) (context.Context, func(error)) {
	ctx, sp := glass.StartSpan(ctx, "custom", name, "")
	return ctx, sp.End
}
