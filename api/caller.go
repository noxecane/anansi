package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/noxecane/anansi/internal/caller"
	"github.com/noxecane/anansi/jwt"
	"github.com/rs/zerolog"
)

// Caller is who made a request: another service, a user, both (a service acting
// for a user) or neither.
type Caller[U any] struct {
	// Service is the calling service's name, from a verified service token.
	Service string
	// User is the user the request is for, from the service token or the app's
	// resolver.
	User *U
}

// ReceiveConfig says how Receive recognises callers.
type ReceiveConfig[U any] struct {
	// Scheme of service tokens, as in "Authorization: <Scheme> <token>".
	Scheme string
	// Keys of the services allowed to call, by key id (see jwt.KeyMap).
	Keys jwt.Keys
	// User finds the user of any request that isn't a service call, e.g. from a
	// session (see sessions.Resolver). It returns nil for no user; an error is a
	// failure, not a missing user.
	User func(*http.Request) (*U, error)
}

type serviceClaims[U any] struct {
	Service string `json:"service"`
	User    *U     `json:"user,omitempty"`
}

// Receive sets the request's caller, read with CallerOf. A service token names its
// service, which must match the token's key id, and may carry a user; any other
// request gets its user from config.User. A bad service token panics with a 401
// for Recoverer; a request without credentials just has no caller.
func Receive[U any](config ReceiveConfig[U]) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var c caller.Caller

			if token, ok := serviceToken(r, config.Scheme); ok {
				var claims serviceClaims[U]
				kid, err := jwt.Decode(config.Keys, token, &claims)
				if err != nil {
					panic(Err{
						Code:    http.StatusUnauthorized,
						Message: "Your token is either invalid or has expired",
						Err:     err,
					})
				}

				if claims.Service == "" || (kid != "" && kid != claims.Service) {
					panic(Err{
						Code:    http.StatusUnauthorized,
						Message: "Your token is either invalid or has expired",
					})
				}

				c.Service = claims.Service

				// every later line about this request names the calling service
				zerolog.Ctx(r.Context()).UpdateContext(func(l zerolog.Context) zerolog.Context {
					return l.Str("caller_service", claims.Service)
				})
				if claims.User != nil {
					c.User = claims.User
				}
			} else if config.User != nil {
				user, err := config.User(r)
				if err != nil {
					panic(err)
				}
				if user != nil {
					c.User = user
				}
			}

			next.ServeHTTP(w, r.WithContext(caller.With(r.Context(), c)))
		})
	}
}

// CallerOf returns the caller Receive set. U must be the type Receive was given;
// any other type reads as no user.
func CallerOf[U any](ctx context.Context) Caller[U] {
	c := caller.From(ctx)
	user, _ := c.User.(*U)
	return Caller[U]{Service: c.Service, User: user}
}

// RequireUser answers 401 unless the request has a user of type U.
func RequireUser[U any](next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if CallerOf[U](r.Context()).User == nil {
			panic(Err{
				Code:    http.StatusUnauthorized,
				Message: "Your request is not authenticated",
			})
		}
		next.ServeHTTP(w, r)
	})
}

// RequireService answers 401 unless another service made the request.
func RequireService(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if caller.From(r.Context()).Service == "" {
			panic(Err{
				Code:    http.StatusUnauthorized,
				Message: "Your request is not authenticated",
			})
		}
		next.ServeHTTP(w, r)
	})
}

// serviceToken returns the token of an Authorization header in the service scheme.
func serviceToken(r *http.Request, scheme string) (string, bool) {
	fields := strings.Fields(r.Header.Get("Authorization"))
	if scheme == "" || len(fields) != 2 || !strings.EqualFold(fields[0], scheme) {
		return "", false
	}
	return fields[1], true
}
