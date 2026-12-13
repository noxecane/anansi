package requests

import (
	"bytes"
	"context"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/noxecane/anansi/logs"
	"github.com/rs/zerolog"
)

// Timeout is a middleware that cancels ctx after a given timeout and return
// a 504 Gateway Timeout error to the client.
// P.S this was copied directly from go-chi, only removed writing to the response.
// Also note that this middleware can only be used once in the entire stack. Using
// it again has not effect on requests(i.e. the first use is the preferred).
//
// It's required that you select the ctx.Done() channel to check for the signal
// if the context has reached its deadline and return, otherwise the timeout
// signal will be just ignored.
//
// ie. a route/handler may look like:
//
//	 r.Get("/long", func(w http.ResponseWriter, r *http.Request) {
//		 ctx := r.Context()
//		 processTime := time.Duration(rand.Intn(4)+1) * time.Second
//
//		 select {
//		 case <-ctx.Done():
//		 	return
//
//		 case <-time.After(processTime):
//		 	 // The above channel simulates some hard work.
//		 }
//
//		 w.Write([]byte("done"))
//	 })
func Timeout(timeout time.Duration) func(next http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		fn := func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), timeout)
			defer func() { cancel() }()

			r = r.WithContext(ctx)
			next.ServeHTTP(w, r)
		}
		return http.HandlerFunc(fn)
	}
}

// AttachLogger gives each request its own copy of log, and the body paths its
// log lines redact, e.g. "password" or "card.number". Each request continues the
// trace in its traceparent header, or starts one, and every line carries
// trace_id (see logs.Start).
func AttachLogger(log zerolog.Logger, paths ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := logs.Start(r.Context(), log, r.Header.Get(logs.TraceparentHeader), paths...)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// Log writes a line with req when a request arrives, and one with req and res
// when it's answered, both at info. JSON bodies are logged, redacted; place it
// after AttachLogger and a chi ClientIPFrom* middleware, before Recoverer.
func Log(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log := zerolog.Ctx(r.Context())
		paths := logs.Paths(r.Context())

		var body []byte
		if logs.IsJSON(r.Header) && r.Body != nil {
			var err error
			if body, err = ReadBody(r); err != nil {
				panic(err)
			}
		}

		req := logs.Request(r, body, paths)
		log.Info().Interface("req", req).Msg("")

		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		tee := &jsonTee{header: ww.Header()}
		ww.Tee(tee)

		next.ServeHTTP(ww, r)

		status := ww.Status()
		if status == 0 {
			status = http.StatusOK
		}
		res := logs.Response(status, ww.Header(), tee.buf.Bytes(), paths)
		log.Info().Interface("req", req).Interface("res", res).Msg("")
	})
}

// jsonTee keeps a copy of the response body, only when it's JSON.
type jsonTee struct {
	header http.Header
	buf    bytes.Buffer
}

func (t *jsonTee) Write(p []byte) (int, error) {
	if logs.IsJSON(t.header) {
		t.buf.Write(p)
	}
	return len(p), nil
}
