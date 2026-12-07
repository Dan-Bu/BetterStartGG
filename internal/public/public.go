// Package public marks requests that arrived through the internet tunnel
// (Cloudflare quick tunnel), as opposed to the venue network or the laptop.
// Those requests never count as "the laptop", never get TO rights and only
// reach player and read-only routes.
package public

import (
	"context"
	"net/http"
)

type key struct{}

// With marks ctx as coming through the tunnel.
func With(ctx context.Context) context.Context { return context.WithValue(ctx, key{}, true) }

// Is reports whether r came through the tunnel.
func Is(r *http.Request) bool {
	v, _ := r.Context().Value(key{}).(bool)
	return v
}
