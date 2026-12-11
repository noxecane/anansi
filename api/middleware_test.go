package api

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"

	"github.com/noxecane/anansi/json"
	"github.com/noxecane/anansi/requests"
)

func TestRecoverer(t *testing.T) {
	router := chi.NewRouter()
	logOut := &bytes.Buffer{}

	router.Use(requests.AttachLogger(zerolog.New(logOut).With().Logger()))
	router.With(Recoverer("production")).Get("/", func(w http.ResponseWriter, r *http.Request) {
		panic(Err{
			Code:    http.StatusBadRequest,
			Message: "Request is bad",
		})
	})

	router.With(
		requests.Timeout(time.Second),
		Recoverer("production"),
	).Get("/timeout", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			panic(context.DeadlineExceeded)
		case <-time.After(time.Second * 2):
			_, _ = w.Write([]byte(""))
		}
	})

	router.With(Recoverer("production")).Get("/panic", func(_ http.ResponseWriter, _ *http.Request) {
		panic(errors.New("failure"))
	})

	router.With(Recoverer("production")).Get("/panic-string", func(_ http.ResponseWriter, _ *http.Request) {
		panic("not an error")
	})

	t.Run("recovers from api.Err", func(t *testing.T) {
		defer logOut.Reset()

		res := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/", nil)
		router.ServeHTTP(res, req)

		if res.Code != http.StatusBadRequest {
			t.Errorf("Expected the status code to be %d, got %d", http.StatusBadRequest, res.Code)
		}
	})

	t.Run("recovers from context timeout", func(t *testing.T) {
		defer logOut.Reset()

		res := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/timeout", nil)
		router.ServeHTTP(res, req)

		if res.Code != http.StatusGatewayTimeout {
			t.Errorf("Expected the status code to be %d, got %d", http.StatusGatewayTimeout, res.Code)
		}

		var log errLog
		_ = json.Unmarshal(logOut.Bytes(), &log)

		if log.Err.Message != context.DeadlineExceeded.Error() {
			t.Errorf("Expected logger to log error as %s, got %s", context.DeadlineExceeded, log.Err.Message)
		}
	})

	t.Run("recovers from a random error", func(t *testing.T) {
		defer logOut.Reset()

		res := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/panic", nil)
		router.ServeHTTP(res, req)

		if res.Code != http.StatusInternalServerError {
			t.Errorf("Expected the status code to be %d, got %d", http.StatusInternalServerError, res.Code)
		}

		var log errLog
		_ = json.Unmarshal(logOut.Bytes(), &log)

		if log.Err.Message != "failure" {
			t.Errorf(`Expected logger to log "failure", got %s`, log.Err.Message)
		}
		if !strings.Contains(log.Err.Stack, "goroutine") {
			t.Errorf("Expected the stack to be logged, got %q", log.Err.Stack)
		}
	})

	t.Run("recovers from a panic that isn't an error", func(t *testing.T) {
		defer logOut.Reset()

		res := httptest.NewRecorder()
		router.ServeHTTP(res, httptest.NewRequest("GET", "/panic-string", nil))

		if res.Code != http.StatusInternalServerError {
			t.Errorf("Expected the status code to be %d, got %d", http.StatusInternalServerError, res.Code)
		}

		var log errLog
		_ = json.Unmarshal(logOut.Bytes(), &log)
		if log.Err.Message != "not an error" {
			t.Errorf(`Expected logger to log "not an error", got %q`, log.Err.Message)
		}
	})
}
