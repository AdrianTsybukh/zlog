package source

import "context"

type Source interface {
	Stream(ctx context.Context, out chan<- string) error
}
