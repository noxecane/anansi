package requests

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/noxecane/anansi/json"
	"github.com/rs/zerolog"
)

func TestTimeout(t *testing.T) {
	router := chi.NewRouter()
	success := []byte("success")
	failed := []byte("failed")

	router.Use(Timeout(time.Second))
	router.Get("/timeout", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			_, _ = w.Write(success)
			return
		case <-time.After(2 * time.Second):
		}
		_, _ = w.Write(failed)
	})

	res := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/timeout", nil)
	router.ServeHTTP(res, req)

	if res.Body.String() != string(success) {
		t.Errorf("Expected http to return %s string got %s", string(success), res.Body.String())
	}
}

func TestAttachLog(t *testing.T) {
	router := chi.NewRouter()
	success := []byte("success")
	failed := []byte("failed")
	logOut := &bytes.Buffer{}

	logger := zerolog.
		New(logOut).
		With().
		Timestamp().
		Logger()

	router.Use(AttachLogger(logger))
	router.Get("/attach", func(w http.ResponseWriter, r *http.Request) {
		log := zerolog.Ctx(r.Context())
		if log.GetLevel() == zerolog.Disabled {
			_, _ = w.Write(failed)
			return
		}

		_, _ = w.Write(success)
	})

	res := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/attach", nil)
	router.ServeHTTP(res, req)

	if res.Body.String() != string(success) {
		t.Error("Expected logger to be attached to request")
	}
}

type logLine struct {
	Req struct {
		Method        string         `json:"method"`
		URL           string         `json:"url"`
		Headers       map[string]any `json:"headers"`
		RemoteAddress string         `json:"remoteAddress"`
		Body          map[string]any `json:"body"`
	} `json:"req"`
	Res *struct {
		StatusCode int            `json:"statusCode"`
		Headers    map[string]any `json:"headers"`
		Body       map[string]any `json:"body"`
	} `json:"res"`
}

func readLines(t *testing.T, out *bytes.Buffer) []logLine {
	t.Helper()
	var lines []logLine
	for _, raw := range bytes.Split(bytes.TrimSpace(out.Bytes()), []byte("\n")) {
		var l logLine
		if err := json.Unmarshal(raw, &l); err != nil {
			t.Fatalf("bad log line %s: %v", raw, err)
		}
		lines = append(lines, l)
	}
	return lines
}

func TestLog(t *testing.T) {
	logOut := &bytes.Buffer{}

	router := chi.NewRouter()
	router.Use(
		middleware.ClientIPFromHeader("Do-Connecting-Ip"),
		AttachLogger(zerolog.New(logOut), "password"),
		Log,
	)
	router.Post("/json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "sid=secret; Path=/; HttpOnly")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":1,"password":"new-one"}`))
	})
	router.Post("/form", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})

	t.Run("logs the request on arrival and with its response", func(t *testing.T) {
		defer logOut.Reset()

		body := `{"name":"Ada","password":"hunter2","card":{"password":"1234"}}`
		req := httptest.NewRequest("POST", "/json?token=abc&page=2", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer abc")
		req.Header.Set("Do-Connecting-Ip", "203.0.113.9")
		router.ServeHTTP(httptest.NewRecorder(), req)

		lines := readLines(t, logOut)
		if len(lines) != 2 {
			t.Fatalf("expected 2 lines, got %d", len(lines))
		}
		if lines[0].Res != nil {
			t.Error("expected no res on the arrival line")
		}

		got := lines[1]
		if got.Req.Method != "POST" || got.Req.RemoteAddress != "203.0.113.9" {
			t.Errorf("expected POST from the client's IP, got %s from %s", got.Req.Method, got.Req.RemoteAddress)
		}
		if got.Req.Body["name"] != "Ada" || got.Req.Body["password"] != "[REDACTED]" {
			t.Errorf("expected name kept and password redacted, got %v", got.Req.Body)
		}
		if card, _ := got.Req.Body["card"].(map[string]any); card["password"] != "[REDACTED]" {
			t.Errorf("expected nested password redacted, got %v", got.Req.Body["card"])
		}
		if auth, _ := got.Req.Headers["authorization"].(string); !strings.HasPrefix(auth, "Bearer [REDACTED sha256:") {
			t.Errorf("expected the token fingerprinted, got %q", auth)
		}
		if strings.Contains(got.Req.URL, "abc") || !strings.Contains(got.Req.URL, "token=[REDACTED sha256:") {
			t.Errorf("expected query values fingerprinted, got %q", got.Req.URL)
		}

		if got.Res == nil || got.Res.StatusCode != http.StatusCreated {
			t.Fatalf("expected res with 201, got %+v", got.Res)
		}
		if got.Res.Body["id"] != float64(1) || got.Res.Body["password"] != "[REDACTED]" {
			t.Errorf("expected the response body redacted, got %v", got.Res.Body)
		}
		if c, _ := got.Res.Headers["set-cookie"].(string); !strings.HasPrefix(c, "sid=[REDACTED sha256:") || !strings.HasSuffix(c, "; Path=/; HttpOnly") {
			t.Errorf("expected the cookie fingerprinted with its attributes kept, got %q", c)
		}
	})

	t.Run("leaves out bodies that aren't JSON", func(t *testing.T) {
		defer logOut.Reset()

		req := httptest.NewRequest("POST", "/form", strings.NewReader(url.Values{"password": {"x"}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		router.ServeHTTP(httptest.NewRecorder(), req)

		got := readLines(t, logOut)[1]
		if got.Req.Body != nil || got.Res.Body != nil {
			t.Errorf("expected no bodies, got %v and %v", got.Req.Body, got.Res.Body)
		}
		if got.Res.StatusCode != http.StatusOK {
			t.Errorf("expected 200, got %d", got.Res.StatusCode)
		}
	})
}

func TestAttachLoggerTrace(t *testing.T) {
	logOut := &bytes.Buffer{}
	router := chi.NewRouter()
	router.Use(AttachLogger(zerolog.New(logOut)), Log)
	router.Get("/", func(w http.ResponseWriter, r *http.Request) {})

	traces := func(traceparent string) []string {
		logOut.Reset()
		req := httptest.NewRequest("GET", "/", nil)
		if traceparent != "" {
			req.Header.Set("traceparent", traceparent)
		}
		router.ServeHTTP(httptest.NewRecorder(), req)

		var ids []string
		for _, raw := range bytes.Split(bytes.TrimSpace(logOut.Bytes()), []byte("\n")) {
			var l struct {
				TraceID string `json:"trace_id"`
			}
			if err := json.Unmarshal(raw, &l); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, l.TraceID)
		}
		return ids
	}

	t.Run("continues the caller's trace on every line", func(t *testing.T) {
		ids := traces("00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
		if len(ids) != 2 || ids[0] != "4bf92f3577b34da6a3ce929d0e0e4736" || ids[1] != ids[0] {
			t.Errorf("got %v", ids)
		}
	})

	t.Run("starts a trace per request without one", func(t *testing.T) {
		a, b := traces(""), traces("")
		if len(a[0]) != 32 || a[0] != a[1] || a[0] == b[0] {
			t.Errorf("got %v and %v", a, b)
		}
	})
}
