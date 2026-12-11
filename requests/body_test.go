package requests

import (
	"bytes"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadBody(t *testing.T) {
	data := "some-strings"
	req := httptest.NewRequest("POST", "http://www.example.com", strings.NewReader(data))

	b, err := ReadBody(req)
	if err != nil {
		t.Fatal(err)
	}

	if string(b) != data {
		t.Errorf("Expected request body to be %s, got %s", data, string(b))
	}

	// make sure we can still read the body
	b2, _ := io.ReadAll(req.Body)
	if !bytes.Equal(b, b2) {
		t.Errorf("Expected body to remain unchanged, got %s", string(b2))
	}
}
