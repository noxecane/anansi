package api

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/noxecane/anansi/json"
	"github.com/noxecane/anansi/jwt"
	"github.com/noxecane/anansi/requests"
	"github.com/rs/zerolog"
)

type testUser struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

var (
	billingKey = []byte("Die8ohsuyahno5dohL6oofaiShie3fie")
	ordersKey  = []byte("ahng5eeTh9aiPh0ohjie7ooRoo4eiPhe")
)

// receiveRouter serves "/" through Receive, reporting the caller it saw. The
// user resolver finds Ada for "Bearer ada" and fails for "Bearer broken".
func receiveRouter(seen *Caller[testUser], mw ...func(http.Handler) http.Handler) http.Handler {
	r := chi.NewRouter()
	r.Use(Recoverer("production"))
	r.Use(Receive(ReceiveConfig[testUser]{
		Scheme: "Anansi",
		Keys:   jwt.KeyMap(map[string][]byte{"billing": billingKey, "orders": ordersKey}),
		User: func(r *http.Request) (*testUser, error) {
			switch r.Header.Get("Authorization") {
			case "Bearer ada":
				return &testUser{1, "Ada"}, nil
			case "Bearer broken":
				return nil, errors.New("store unreachable")
			default:
				return nil, nil
			}
		},
	}))
	r.With(mw...).Get("/", func(w http.ResponseWriter, r *http.Request) {
		*seen = CallerOf[testUser](r.Context())
	})
	return r
}

func mintServiceToken(t *testing.T, secret []byte, kid string, claims any) string {
	t.Helper()
	token, err := jwt.Encode(secret, time.Minute, claims, kid)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func serve(h http.Handler, authorization string) *httptest.ResponseRecorder {
	res := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	h.ServeHTTP(res, req)
	return res
}

func TestReceive(t *testing.T) {
	t.Run("has no caller without credentials", func(t *testing.T) {
		var seen Caller[testUser]
		res := serve(receiveRouter(&seen), "")

		if res.Code != http.StatusOK || seen.Service != "" || seen.User != nil {
			t.Errorf("expected 200 and no caller, got %d and %+v", res.Code, seen)
		}
	})

	t.Run("gets the user from the resolver", func(t *testing.T) {
		var seen Caller[testUser]
		serve(receiveRouter(&seen), "Bearer ada")

		if seen.Service != "" || seen.User == nil || seen.User.Name != "Ada" {
			t.Errorf("expected user Ada and no service, got %+v", seen)
		}
	})

	t.Run("gets the service and its user from a service token", func(t *testing.T) {
		token := mintServiceToken(t, billingKey, "billing", map[string]any{
			"service": "billing", "user": testUser{2, "Grace"},
		})

		var seen Caller[testUser]
		serve(receiveRouter(&seen), "anansi "+token) // scheme is case-insensitive

		if seen.Service != "billing" || seen.User == nil || seen.User.Name != "Grace" {
			t.Errorf("expected billing acting for Grace, got %+v", seen)
		}
	})

	t.Run("gets just the service from a service token without user", func(t *testing.T) {
		token := mintServiceToken(t, ordersKey, "orders", map[string]any{"service": "orders"})

		var seen Caller[testUser]
		serve(receiveRouter(&seen), "Anansi "+token)

		if seen.Service != "orders" || seen.User != nil {
			t.Errorf("expected orders and no user, got %+v", seen)
		}
	})

	for name, token := range map[string]func(t *testing.T) string{
		"a service using another service's key id": func(t *testing.T) string {
			return mintServiceToken(t, billingKey, "billing", map[string]any{"service": "orders"})
		},
		"a token naming no service": func(t *testing.T) string {
			return mintServiceToken(t, billingKey, "billing", map[string]any{})
		},
		"an unknown key id": func(t *testing.T) string {
			return mintServiceToken(t, billingKey, "payroll", map[string]any{"service": "payroll"})
		},
		"garbage": func(t *testing.T) string { return "not.a.token" },
	} {
		t.Run("answers 401 for "+name, func(t *testing.T) {
			var seen Caller[testUser]
			res := serve(receiveRouter(&seen), "Anansi "+token(t))

			if res.Code != http.StatusUnauthorized {
				t.Errorf("expected 401, got %d", res.Code)
			}
		})
	}

	t.Run("answers 500 when the resolver fails", func(t *testing.T) {
		var seen Caller[testUser]
		res := serve(receiveRouter(&seen), "Bearer broken")

		if res.Code != http.StatusInternalServerError {
			t.Errorf("expected 500, got %d", res.Code)
		}
	})

	t.Run("reads as no user with the wrong type", func(t *testing.T) {
		r := chi.NewRouter()
		r.Use(Receive(ReceiveConfig[testUser]{
			User: func(*http.Request) (*testUser, error) { return &testUser{1, "Ada"}, nil },
		}))

		var user *struct{ Name string }
		r.Get("/", func(w http.ResponseWriter, r *http.Request) {
			user = CallerOf[struct{ Name string }](r.Context()).User
		})
		serve(r, "")

		if user != nil {
			t.Errorf("expected no user, got %+v", user)
		}
	})
}

func TestRequireUser(t *testing.T) {
	var seen Caller[testUser]
	h := receiveRouter(&seen, RequireUser[testUser])

	if res := serve(h, ""); res.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 without a user, got %d", res.Code)
	}
	if res := serve(h, "Bearer ada"); res.Code != http.StatusOK {
		t.Errorf("expected 200 with a user, got %d", res.Code)
	}
}

func TestRequireService(t *testing.T) {
	var seen Caller[testUser]
	h := receiveRouter(&seen, RequireService)

	if res := serve(h, "Bearer ada"); res.Code != http.StatusUnauthorized {
		t.Errorf("expected a user's session to get 401, got %d", res.Code)
	}

	token := mintServiceToken(t, billingKey, "billing", map[string]any{"service": "billing"})
	if res := serve(h, "Anansi "+token); res.Code != http.StatusOK {
		t.Errorf("expected a service token to get 200, got %d", res.Code)
	}
}

func TestReceiveLogsCallerService(t *testing.T) {
	logOut := &bytes.Buffer{}

	r := chi.NewRouter()
	r.Use(requests.AttachLogger(zerolog.New(logOut)), requests.Log)
	r.Mount("/", receiveRouter(new(Caller[testUser])))

	token := mintServiceToken(t, billingKey, "billing", map[string]any{"service": "billing"})
	serve(r, "Anansi "+token)

	lines := bytes.Split(bytes.TrimSpace(logOut.Bytes()), []byte("\n"))
	var last struct {
		CallerService string `json:"caller_service"`
	}
	if err := json.Unmarshal(lines[len(lines)-1], &last); err != nil {
		t.Fatal(err)
	}
	if last.CallerService != "billing" {
		t.Errorf("expected the response line to name billing, got %q", last.CallerService)
	}
}
