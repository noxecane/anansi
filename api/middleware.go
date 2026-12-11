package api

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"runtime"

	"github.com/noxecane/anansi/logs"
	"github.com/rs/zerolog"
)

// STACK_SIZE is the number of bytes of stack logged when recovering from a panic
var STACK_SIZE = 12 * 1024

// Recoverer creates a middleware that handles panics from chi controllers. It handles
// printing(optionally stack trace in dev env) and responding to the client for all
// errors except Err.
//
// Note that all errors(bar Err and request context timeouts) respond with a 500
func Recoverer(env string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		fn := func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rvr := recover(); rvr != nil && rvr != http.ErrAbortHandler {
					if e, ok := rvr.(Err); ok {
						Error(r, w, e)
					} else {
						ctx := r.Context()
						err, ok := rvr.(error)
						if !ok {
							err = fmt.Errorf("%v", rvr)
						}

						stack := make([]byte, STACK_SIZE)
						stack = stack[:runtime.Stack(stack, false)]

						// always log errors regardless of the type
						zerolog.Ctx(ctx).Error().Interface("err", logs.Err(err, stack)).Msg("")

						// give dev a chance to trace unknown errors
						if env == "dev" || env == "test" {
							fmt.Fprintf(os.Stderr, "recovering from panic:\n%s", stack)
						}

						// make sure timeouts are reported as 504
						if ctx.Err() == context.DeadlineExceeded {
							http.Error(w, http.StatusText(http.StatusGatewayTimeout), http.StatusGatewayTimeout)
						} else {
							http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
						}
					}
				}
			}()

			next.ServeHTTP(w, r)
		}

		return http.HandlerFunc(fn)
	}
}
