package startgg

import (
	"context"
	"iter"
)

// MaxObjects is start.gg's per-request object limit (nested objects included).
const MaxObjects = 1000

// PerPage returns the largest page size that keeps a paginated request under
// MaxObjects. costPerNode is the number of objects one node expands to
// (node + nested objects, e.g. a set with 2 slots × entrant = 5); overhead
// counts the objects outside the connection (parent event, pageInfo…).
func PerPage(costPerNode, overhead int) int {
	if costPerNode < 1 {
		costPerNode = 1
	}
	n := (MaxObjects - overhead) / costPerNode
	switch {
	case n < 1:
		return 1
	case n > 500: // start.gg caps perPage well below this anyway
		return 500
	default:
		return n
	}
}

// PageInfo is the subset of start.gg's PageInfo needed to iterate.
type PageInfo struct {
	Total      int
	TotalPages int
}

// FetchPage loads page (1-based) and returns its nodes plus page info.
type FetchPage[T any] func(ctx context.Context, page int) ([]T, PageInfo, error)

// Pages iterates all nodes across pages. Iteration stops at the first error,
// which is yielded with the zero value of T.
func Pages[T any](ctx context.Context, fetch FetchPage[T]) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		for page := 1; ; page++ {
			nodes, info, err := fetch(ctx, page)
			if err != nil {
				var zero T
				yield(zero, err)
				return
			}
			for _, n := range nodes {
				if !yield(n, nil) {
					return
				}
			}
			if len(nodes) == 0 || page >= info.TotalPages {
				return
			}
		}
	}
}

// All collects every node from Pages.
func All[T any](ctx context.Context, fetch FetchPage[T]) ([]T, error) {
	var out []T
	for n, err := range Pages(ctx, fetch) {
		if err != nil {
			return out, err
		}
		out = append(out, n)
	}
	return out, nil
}
