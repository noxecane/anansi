package api

import (
	"net/http"

	"github.com/noxecane/anansi/json"
	"github.com/noxecane/anansi/logs"
	"github.com/noxecane/anansi/responses"
	"github.com/rs/zerolog"
)

// Error sends err as JSON with its status code, and logs it at error if a
// logger is attached to the request.
func Error(r *http.Request, w http.ResponseWriter, err Err) {
	raw, _ := json.Marshal(err)
	responses.Send(w, err.Code, raw)
	logErr(r, err)
}

// logErr logs err at error, with its data redacted.
func logErr(r *http.Request, err Err) {
	zerolog.Ctx(r.Context()).Error().
		Interface("err", errField(err, logs.Paths(r.Context()))).
		Msg("")
}

// errField is the err log field of an Err: its code, and its data redacted like
// a body.
func errField(err Err, paths []string) map[string]any {
	field := logs.Err(err, nil)
	field["code"] = err.Code
	if err.Data != nil {
		field["data"] = logs.Value(err.Data, paths)
	}
	return field
}
