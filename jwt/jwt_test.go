package jwt

import (
	"testing"
	"time"
)

type claims struct {
	Service string `json:"service"`
	User    *user  `json:"user,omitempty"`
}

type user struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

var (
	secretA = []byte("Die8ohsuyahno5dohL6oofaiShie3fie")
	secretB = []byte("ahng5eeTh9aiPh0ohjie7ooRoo4eiPhe")
)

func encode(t *testing.T, secret []byte, ttl time.Duration, v any, kid string) string {
	t.Helper()
	token, err := Encode(secret, ttl, v, kid)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestEncodeDecode(t *testing.T) {
	t.Run("round-trips the data with a single key", func(t *testing.T) {
		token := encode(t, secretA, time.Minute, claims{Service: "a", User: &user{7, "Ada"}}, "")

		var c claims
		kid, err := Decode(Key(secretA), token, &c)
		if err != nil {
			t.Fatal(err)
		}
		if kid != "" {
			t.Errorf("expected no kid, got %q", kid)
		}
		if c.Service != "a" || c.User == nil || c.User.Name != "Ada" {
			t.Errorf("unexpected claims %+v", c)
		}
	})

	t.Run("picks the key by kid and returns it", func(t *testing.T) {
		keys := KeyMap(map[string][]byte{"a": secretA, "b": secretB})
		token := encode(t, secretB, time.Minute, claims{Service: "b"}, "b")

		var c claims
		kid, err := Decode(keys, token, &c)
		if err != nil {
			t.Fatal(err)
		}
		if kid != "b" || c.Service != "b" {
			t.Errorf("expected kid and service b, got kid %q, service %q", kid, c.Service)
		}
	})

	t.Run("rejects a kid that isn't in the map", func(t *testing.T) {
		token := encode(t, secretA, time.Minute, claims{}, "c")

		if _, err := Decode(KeyMap(map[string][]byte{"a": secretA}), token, &claims{}); err != ErrInvalidToken {
			t.Errorf("expected ErrInvalidToken, got %v", err)
		}
	})

	t.Run("rejects a token without kid when decoding by map", func(t *testing.T) {
		token := encode(t, secretA, time.Minute, claims{}, "")

		if _, err := Decode(KeyMap(map[string][]byte{"a": secretA}), token, &claims{}); err != ErrInvalidToken {
			t.Errorf("expected ErrInvalidToken, got %v", err)
		}
	})

	t.Run("rejects a kid that names the wrong key", func(t *testing.T) {
		// signed with a's secret but claiming to be b
		token := encode(t, secretA, time.Minute, claims{}, "b")

		keys := KeyMap(map[string][]byte{"a": secretA, "b": secretB})
		if _, err := Decode(keys, token, &claims{}); err != ErrInvalidToken {
			t.Errorf("expected ErrInvalidToken, got %v", err)
		}
	})

	t.Run("rejects garbage", func(t *testing.T) {
		if _, err := Decode(Key(secretA), "not.a.token", &claims{}); err != ErrInvalidToken {
			t.Errorf("expected ErrInvalidToken, got %v", err)
		}
	})

	t.Run("expires after the ttl", func(t *testing.T) {
		token := encode(t, secretA, time.Second, claims{}, "")

		time.Sleep(2100 * time.Millisecond)

		if _, err := Decode(Key(secretA), token, &claims{}); err != ErrJWTExpired {
			t.Errorf("expected ErrJWTExpired, got %v", err)
		}
	})
}
