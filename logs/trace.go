package logs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/rs/zerolog"
)

// TraceparentHeader carries the W3C trace context between services, e.g.
// "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01".
const TraceparentHeader = "traceparent"

type traceKey struct{}

type trace struct {
	id    string // 32 hex characters
	flags string // 2 hex characters
}

// Start begins a unit of work: a request, a job run, a script. It continues
// traceparent's trace when it's a valid W3C traceparent, and otherwise starts a
// new one, then attaches log to ctx as With does, with trace_id on every line.
// Pass "" for work that starts here, such as a job:
//
//	ctx = logs.Start(ctx, log.With().Str("job", "nightly-sync").Logger(), "")
func Start(ctx context.Context, log zerolog.Logger, traceparent string, paths ...string) context.Context {
	t, ok := parseTraceparent(traceparent)
	if !ok {
		t = trace{id: randomHex(16), flags: "01"}
	}

	ctx = context.WithValue(ctx, traceKey{}, t)
	return With(ctx, log.With().Str("trace_id", t.id).Logger(), paths...)
}

// TraceID returns the trace id Start put in ctx, or "" outside one.
func TraceID(ctx context.Context) string {
	t, _ := ctx.Value(traceKey{}).(trace)
	return t.id
}

// Traceparent is the traceparent to send with a call leaving ctx's work: its
// trace with a new span id, or a new trace outside one.
func Traceparent(ctx context.Context) string {
	t, ok := ctx.Value(traceKey{}).(trace)
	if !ok {
		t = trace{id: randomHex(16), flags: "01"}
	}
	return "00-" + t.id + "-" + randomHex(8) + "-" + t.flags
}

var traceparentPattern = regexp.MustCompile(`^00-([0-9a-f]{32})-([0-9a-f]{16})-([0-9a-f]{2})$`)

// parseTraceparent reads a version 00 traceparent. All-zero ids are invalid, as
// the spec says.
func parseTraceparent(v string) (trace, bool) {
	m := traceparentPattern.FindStringSubmatch(v)
	if m == nil || strings.Trim(m[1], "0") == "" || strings.Trim(m[2], "0") == "" {
		return trace{}, false
	}
	return trace{id: m[1], flags: m[3]}, true
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b) // never fails, per crypto/rand
	return hex.EncodeToString(b)
}
