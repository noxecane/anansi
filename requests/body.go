package requests

import (
	"bytes"
	"io"
	"net/http"
)

// ReadBody extracts the bytes in a request body without destroying the contents of the body.
// Returns an error if reading body fails.
func ReadBody(r *http.Request) ([]byte, error) {
	var buffer bytes.Buffer

	// copy request body to in memory buffer while being read
	readSplit := io.TeeReader(r.Body, &buffer)
	body, err := io.ReadAll(readSplit)
	if err != nil {
		return nil, err
	}

	// return what you collected
	r.Body = io.NopCloser(&buffer)

	return body, nil
}
