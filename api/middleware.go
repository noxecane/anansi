package api

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"

	"github.com/noxecane/anansi/logs"
	"github.com/rs/zerolog"
)

// STACK_SIZE is the number of bytes of stack logged when recovering from a panic
var STACK_SIZE = 12 * 1024

// Recoverer creates a middleware that handles panics from chi controllers. A
// panicked Err is answered as JSON with its code; any other panic is logged with
// its stack (also printed to stderr in dev and test) and answered with a plain
// 500, or a 504 when the request's deadline passed.
func Recoverer(env string) func(http.Handler) http.Handler {
	return RecovererHTML(env, nil)
}

// ErrorPage renders err as an HTML page for a browser. err.Code is the status
// to answer with; err.Message is safe to show, since for an unexpected panic it
// is only the status text. Render into a buffer before writing, so a page that
// fails halfway hasn't sent anything and the JSON fallback can still answer.
type ErrorPage func(w http.ResponseWriter, r *http.Request, err Err)

// RecovererHTML is Recoverer for apps that render pages: when the request wants
// HTML (a page load, or an HTMX request) page renders the error instead of
// JSON, so page handlers can panic like API handlers. If page itself panics,
// the error is answered as JSON after all.
func RecovererHTML(env string, page ErrorPage) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		fn := func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				rvr := recover()
				if rvr == nil || rvr == http.ErrAbortHandler {
					return
				}

				e, ok := rvr.(Err)
				if !ok {
					e = unexpected(env, r, rvr)
				}

				if page == nil || !wantsHTML(r) {
					respond(w, r, e, ok)
					return
				}

				if ok {
					logErr(r, e)
				}
				if !renderPage(page, w, r, e) {
					respond(w, r, e, ok)
				}
			}()

			next.ServeHTTP(w, r)
		}

		return http.HandlerFunc(fn)
	}
}

// unexpected logs a panic that isn't an Err, with its stack, and turns it into
// one whose message is only the status text.
func unexpected(env string, r *http.Request, rvr any) Err {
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
	code := http.StatusInternalServerError
	if ctx.Err() == context.DeadlineExceeded {
		code = http.StatusGatewayTimeout
	}
	return Err{Code: code, Message: http.StatusText(code), Err: err}
}

// respond answers without a page: an Err as JSON, an unexpected panic (already
// logged) as plain text.
func respond(w http.ResponseWriter, r *http.Request, e Err, isErr bool) {
	if isErr {
		Error(r, w, e)
		return
	}
	http.Error(w, e.Message, e.Code)
}

// renderPage reports whether page rendered e without panicking.
func renderPage(page ErrorPage, w http.ResponseWriter, r *http.Request, e Err) (rendered bool) {
	defer func() {
		if rvr := recover(); rvr != nil {
			err, ok := rvr.(error)
			if !ok {
				err = fmt.Errorf("%v", rvr)
			}
			zerolog.Ctx(r.Context()).Error().Interface("err", logs.Err(err, nil)).Msg("error page failed to render")
			rendered = false
		}
	}()

	page(w, r, e)
	return true
}

// wantsHTML reports whether the request is from a browser expecting a page: a
// navigation (Accept: text/html) or an HTMX request.
func wantsHTML(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true" || strings.Contains(r.Header.Get("Accept"), "text/html")
}
