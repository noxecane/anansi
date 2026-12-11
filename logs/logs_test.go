package logs

import (
	"net/http"
	"net/url"
	"testing"
)

func TestFingerprint(t *testing.T) {
	// sha256("abc") starts with ba7816bf, as octonet's fingerprint does
	if got := Fingerprint("abc"); got != "[REDACTED sha256:ba7816bf]" {
		t.Errorf("got %q", got)
	}
}

func TestHeaders(t *testing.T) {
	h := http.Header{}
	h.Set("Authorization", "Bearer abc")
	h.Set("Cookie", "a=abc; b=abc")
	h.Add("X-Many", "1")
	h.Add("X-Many", "2")
	h.Set("Accept", "application/json")

	got := Headers(h)
	fp := Fingerprint("abc")

	if got["authorization"] != "Bearer "+fp {
		t.Errorf("authorization: got %v", got["authorization"])
	}
	if got["cookie"] != "a="+fp+"; b="+fp {
		t.Errorf("cookie: got %v", got["cookie"])
	}
	if many, _ := got["x-many"].([]string); len(many) != 2 {
		t.Errorf("x-many: expected a list, got %v", got["x-many"])
	}
	if got["accept"] != "application/json" {
		t.Errorf("accept: got %v", got["accept"])
	}
}

func TestURL(t *testing.T) {
	u, _ := url.Parse("/rooms?token=abc&empty=&page=2")
	want := "/rooms?empty=&page=" + Fingerprint("2") + "&token=" + Fingerprint("abc")
	if got := URL(u); got != want {
		t.Errorf("got %q, want %q", got, want)
	}

	u, _ = url.Parse("/rooms")
	if got := URL(u); got != "/rooms" {
		t.Errorf("got %q", got)
	}
}

func TestJSON(t *testing.T) {
	raw := []byte(`{"password":"a","card":{"number":"4242","cvc":"1"},"items":[{"password":"b"}],"big":12345678901234567890}`)
	got := string(JSON(raw, []string{"password", "card.number"}))
	want := `{"big":12345678901234567890,"card":{"cvc":"1","number":"[REDACTED]"},"items":[{"password":"[REDACTED]"}],"password":"[REDACTED]"}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	if JSON([]byte("not json"), nil) != nil {
		t.Error("expected nil for a body that isn't JSON")
	}
}
