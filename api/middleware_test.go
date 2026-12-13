package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

func TestRecovererHTML(t *testing.T) {
	logOut := &bytes.Buffer{}

	// the app's page: shows the code and message, and breaks on request
	page := func(w http.ResponseWriter, r *http.Request, err Err) {
		if r.URL.Query().Get("broken-page") != "" {
			panic("page template failed")
		}
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(err.Code)
		fmt.Fprintf(w, "<h1>%d %s</h1>", err.Code, err.Message)
	}

	router := chi.NewRouter()
	router.Use(requests.AttachLogger(zerolog.New(logOut)), RecovererHTML("production", page))
	router.Get("/missing", func(_ http.ResponseWriter, _ *http.Request) {
		panic(Err{Code: http.StatusNotFound, Message: "We couldn't find that bottle"})
	})
	router.Get("/broken", func(_ http.ResponseWriter, _ *http.Request) {
		panic(errors.New("database unreachable"))
	})

	get := func(path string, headers map[string]string) *httptest.ResponseRecorder {
		logOut.Reset()
		req := httptest.NewRequest("GET", path, nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res
	}
	browser := map[string]string{"Accept": "text/html,application/xhtml+xml,*/*;q=0.8"}

	t.Run("renders an Err as a page for a browser", func(t *testing.T) {
		res := get("/missing", browser)
		if res.Code != http.StatusNotFound || res.Body.String() != "<h1>404 We couldn't find that bottle</h1>" {
			t.Errorf("expected the 404 page, got %d %q", res.Code, res.Body.String())
		}
		if !strings.Contains(logOut.String(), `"code":404`) {
			t.Errorf("expected the error logged, got %s", logOut.String())
		}
	})

	t.Run("renders a page for an HTMX request", func(t *testing.T) {
		res := get("/missing", map[string]string{"HX-Request": "true", "Accept": "*/*"})
		if !strings.HasPrefix(res.Body.String(), "<h1>404") {
			t.Errorf("expected the page, got %q", res.Body.String())
		}
	})

	t.Run("answers an API request with JSON", func(t *testing.T) {
		res := get("/missing", map[string]string{"Accept": "application/json"})
		var body Err
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || body.Message != "We couldn't find that bottle" {
			t.Errorf("expected the JSON error, got %q", res.Body.String())
		}
	})

	t.Run("shows only the status text for an unexpected panic", func(t *testing.T) {
		res := get("/broken", browser)
		if res.Code != http.StatusInternalServerError || res.Body.String() != "<h1>500 Internal Server Error</h1>" {
			t.Errorf("expected the 500 page, got %d %q", res.Code, res.Body.String())
		}
		if strings.Count(logOut.String(), "database unreachable") != 1 || !strings.Contains(logOut.String(), "goroutine") {
			t.Errorf("expected the cause logged once with its stack, got %s", logOut.String())
		}
	})

	t.Run("falls back to JSON when the page itself fails", func(t *testing.T) {
		res := get("/missing?broken-page=1", browser)
		var body Err
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || res.Code != http.StatusNotFound {
			t.Errorf("expected the JSON 404, got %d %q", res.Code, res.Body.String())
		}
		if !strings.Contains(logOut.String(), "page template failed") {
			t.Errorf("expected the page failure logged, got %s", logOut.String())
		}
	})

	t.Run("falls back to plain text for an unexpected panic when the page fails", func(t *testing.T) {
		res := get("/broken?broken-page=1", browser)
		if res.Code != http.StatusInternalServerError || !strings.Contains(res.Body.String(), "Internal Server Error") {
			t.Errorf("expected the plain 500, got %d %q", res.Code, res.Body.String())
		}
	})
}
