package api

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/noxecane/anansi/json"
	"github.com/noxecane/anansi/requests"
	"github.com/rs/zerolog"
	"syreclabs.com/go/faker"
)

type errLog struct {
	Err struct {
		Message string         `json:"message"`
		Name    string         `json:"name"`
		Code    int            `json:"code"`
		Data    map[string]any `json:"data"`
		Stack   string         `json:"stack"`
	} `json:"err"`
}

func TestErr(t *testing.T) {
	type metadata struct {
		Name     string `json:"name"`
		Password string `json:"password"`
	}

	router := chi.NewRouter()
	name := faker.Name().Name()
	logOut := &bytes.Buffer{}
	errMessage := "Cannot process request"
	internalErr := "cannot process request"

	router.Get("/", func(w http.ResponseWriter, r *http.Request) {
		Error(r, w, Err{
			Code:    http.StatusUnprocessableEntity,
			Message: errMessage,
			Data:    metadata{Name: name},
			Err:     errors.New(internalErr),
		})
	})

	router.
		With(requests.AttachLogger(zerolog.New(logOut).With().Logger(), "password")).
		Get("/logged", func(w http.ResponseWriter, r *http.Request) {
			Error(r, w, Err{
				Code:    http.StatusUnprocessableEntity,
				Message: errMessage,
				Data:    metadata{name, "hunter2"},
				Err:     errors.New(internalErr),
			})
		})

	t.Run("sends api. response", func(t *testing.T) {
		res := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/", nil)
		router.ServeHTTP(res, req)

		resp := Err{}
		err := json.Unmarshal(res.Body.Bytes(), &resp)
		if err != nil {
			t.Fatal(err)
		}

		if res.Code != http.StatusUnprocessableEntity {
			t.Errorf("Expected the status code to be %d, got %d", http.StatusUnprocessableEntity, res.Code)
		}

		if resp.Message != errMessage {
			t.Errorf("Expected error message to be %s, got %s", errMessage, resp.Message)
		}

		if resp.Err != nil {
			t.Errorf("Expected error to be discarded during serialization, got %s", resp.Err)
		}

		m := resp.Data.(map[string]interface{})
		mName := m["name"].(string)
		if mName != name {
			t.Errorf("Expected the name to be %s, got %s", name, mName)
		}
	})

	t.Run("logs the error with its data redacted", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/logged", nil)
		router.ServeHTTP(httptest.NewRecorder(), req)

		var log errLog
		if err := json.Unmarshal(logOut.Bytes(), &log); err != nil {
			t.Fatal(err)
		}

		if log.Err.Message != errMessage+": "+internalErr {
			t.Errorf("expected the message with its cause, got %q", log.Err.Message)
		}
		if log.Err.Name != "api.Err" || log.Err.Code != http.StatusUnprocessableEntity {
			t.Errorf("expected name api.Err and code 422, got %q and %d", log.Err.Name, log.Err.Code)
		}
		if log.Err.Data["name"] != name || log.Err.Data["password"] != "[REDACTED]" {
			t.Errorf("expected name kept and password redacted, got %v", log.Err.Data)
		}
	})
}
