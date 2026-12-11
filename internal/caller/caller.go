// Package caller keeps who made a request in its context, shared by api, which
// sets it, and ajax, which passes the user on to other services.
package caller

import "context"

// Caller is the calling service, if any, and the user the request is for, if
// any.
type Caller struct {
	Service string
	User    any
}

type key struct{}

// With returns a copy of ctx carrying c.
func With(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, key{}, c)
}

// From returns the caller in ctx, empty if there is none.
func From(ctx context.Context) Caller {
	c, _ := ctx.Value(key{}).(Caller)
	return c
}
