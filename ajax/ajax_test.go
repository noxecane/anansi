package ajax

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/noxecane/anansi/api"
	"github.com/noxecane/anansi/internal/caller"
	"github.com/noxecane/anansi/json"
	"github.com/noxecane/anansi/jwt"
	"github.com/noxecane/anansi/logs"
	"github.com/rs/zerolog"
)

var key = []byte("ot4EvohHaeSeeshoo1eih7oow0FooWee")

type user struct {
	Name string `json:"name"`
}

type seen struct {
	Service string `json:"service"`
	User    *user  `json:"user"`
}

func newTestClient() *Client {
	return NewClient(Config{Service: "booking", Scheme: "Service", Key: key})
}

// receiver is a service that knows booking's key and answers with its caller.
func receiver(t *testing.T) *httptest.Server {
	t.Helper()
	receive := api.Receive(api.ReceiveConfig[user]{
		Scheme: "Service",
		Keys:   jwt.KeyMap(map[string][]byte{"booking": key}),
	})
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := api.CallerOf[user](r.Context())
		_ = json.NewEncoder(w).Encode(seen{c.Service, c.User})
	})

	server := httptest.NewServer(api.Recoverer("test")(receive(echo)))
	t.Cleanup(server.Close)
	return server
}

func call(t *testing.T, client *Client, ctx context.Context, url string) seen {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}

	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	if err := GetErr(res); err != nil {
		t.Fatalf("expected success, got %d: %v", res.StatusCode, err)
	}

	var s seen
	if err := GetResponse(res, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func withUser(name string) context.Context {
	return caller.With(context.Background(), caller.Caller{User: &user{name}})
}

func TestClient(t *testing.T) {
	server := receiver(t)
	client := newTestClient()

	t.Run("names the service and no user outside a request", func(t *testing.T) {
		s := call(t, client, context.Background(), server.URL)
		if s.Service != "booking" || s.User != nil {
			t.Errorf("expected booking without a user, got %+v", s)
		}
	})

	t.Run("acts for the user of the request being handled", func(t *testing.T) {
		// a front service whose own Receive finds Ada, calling the receiver
		front := api.Receive(api.ReceiveConfig[user]{
			Scheme: "Service",
			Keys:   jwt.Key(key),
			User:   func(*http.Request) (*user, error) { return &user{"Ada"}, nil },
		})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(call(t, client, r.Context(), server.URL))
		}))

		w := httptest.NewRecorder()
		front.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))

		var s seen
		if err := json.NewDecoder(w.Body).Decode(&s); err != nil {
			t.Fatal(err)
		}
		if s.Service != "booking" || s.User == nil || s.User.Name != "Ada" {
			t.Errorf("expected booking acting for Ada, got %+v", s)
		}
	})

	t.Run("For replaces the request's user and leaves the client alone", func(t *testing.T) {
		s := call(t, client.For(&user{"Grace"}), withUser("Ada"), server.URL)
		if s.User == nil || s.User.Name != "Grace" {
			t.Errorf("expected Grace, got %+v", s.User)
		}

		s = call(t, client, withUser("Ada"), server.URL)
		if s.User == nil || s.User.Name != "Ada" {
			t.Errorf("expected the original client to act for Ada, got %+v", s.User)
		}
	})

	t.Run("For(nil) sends no user, even inside a request", func(t *testing.T) {
		s := call(t, client.For(nil), withUser("Ada"), server.URL)
		if s.Service != "booking" || s.User != nil {
			t.Errorf("expected booking without a user, got %+v", s)
		}
	})

	t.Run("is refused by a service that doesn't know its key", func(t *testing.T) {
		stranger := NewClient(Config{Service: "stranger", Scheme: "Service", Key: key})

		res, err := stranger.Get(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()

		if res.StatusCode != http.StatusUnauthorized {
			t.Errorf("expected 401, got %d", res.StatusCode)
		}
	})

	t.Run("doesn't change the request it's given", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, server.URL, nil)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()

		if auth := req.Header.Get("Authorization"); auth != "" {
			t.Errorf("expected no Authorization on the given request, got %q", auth)
		}
	})
}

func TestRedirects(t *testing.T) {
	server := receiver(t)
	client := newTestClient()

	t.Run("signs a redirect on the same host", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("/old", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/new", http.StatusFound)
		})
		mux.Handle("/new", server.Config.Handler)
		same := httptest.NewServer(mux)
		defer same.Close()

		s := call(t, client, context.Background(), same.URL+"/old")
		if s.Service != "booking" {
			t.Errorf("expected the redirected request to be signed, got %+v", s)
		}
	})

	t.Run("refuses a redirect to another host", func(t *testing.T) {
		elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, server.URL, http.StatusFound)
		}))
		defer elsewhere.Close()

		res, err := client.Get(elsewhere.URL)
		if err == nil {
			res.Body.Close()
			t.Fatal("expected the redirect to be refused")
		}
		if !strings.Contains(err.Error(), "refused redirect to another host") {
			t.Errorf("expected a refused redirect, got %v", err)
		}
	})
}

func TestClientLogs(t *testing.T) {
	logOut := &bytes.Buffer{}
	ctx := logs.With(context.Background(), zerolog.New(logOut), "password")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/missing" {
			w.WriteHeader(http.StatusNotFound)
		}
		_, _ = w.Write([]byte(`{"id":1,"password":"theirs"}`))
	}))
	defer server.Close()

	type line struct {
		Level string `json:"level"`
		Req   struct {
			Headers map[string]any `json:"headers"`
			Data    map[string]any `json:"data"`
		} `json:"axios_req"`
		Res struct {
			StatusCode int            `json:"statusCode"`
			Body       map[string]any `json:"body"`
		} `json:"axios_res"`
	}

	send := func(path string) (line, []byte) {
		logOut.Reset()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+path, strings.NewReader(`{"password":"mine"}`))
		req.Header.Set("Content-Type", "application/json")

		res, err := newTestClient().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)

		var l line
		if n := bytes.Count(bytes.TrimSpace(logOut.Bytes()), []byte("\n")); n != 0 {
			t.Fatalf("expected one line per call, got %d", n+1)
		}
		if err := json.Unmarshal(logOut.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		return l, body
	}

	t.Run("logs the call once, redacted, and leaves the body readable", func(t *testing.T) {
		l, body := send("/")

		if l.Level != "info" || l.Res.StatusCode != http.StatusOK {
			t.Errorf("expected info and 200, got %s and %d", l.Level, l.Res.StatusCode)
		}
		if auth, _ := l.Req.Headers["authorization"].(string); !strings.HasPrefix(auth, "Service [REDACTED sha256:") {
			t.Errorf("expected the service token fingerprinted, got %q", auth)
		}
		if l.Req.Data["password"] != "[REDACTED]" || l.Res.Body["password"] != "[REDACTED]" {
			t.Errorf("expected both bodies redacted, got %v and %v", l.Req.Data, l.Res.Body)
		}
		if string(body) != `{"id":1,"password":"theirs"}` {
			t.Errorf("expected the caller to still read the body, got %s", body)
		}
	})

	t.Run("logs a failed call at error", func(t *testing.T) {
		l, _ := send("/missing")
		if l.Level != "error" || l.Res.StatusCode != http.StatusNotFound {
			t.Errorf("expected error and 404, got %s and %d", l.Level, l.Res.StatusCode)
		}
	})
}

func TestTraceparent(t *testing.T) {
	var got string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("traceparent")
	}))
	defer server.Close()

	ctx := logs.Start(context.Background(), zerolog.Nop(), "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	res, err := newTestClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	if !strings.HasPrefix(got, "00-4bf92f3577b34da6a3ce929d0e0e4736-") || strings.Contains(got, "00f067aa0ba902b7") {
		t.Errorf("expected the trace with a new span, got %q", got)
	}
	if req.Header.Get("traceparent") != "" {
		t.Error("expected the caller's request unchanged")
	}
}
