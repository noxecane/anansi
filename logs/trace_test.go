package logs

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/rs/zerolog"
)

const incoming = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00"

func TestStart(t *testing.T) {
	t.Run("continues a valid traceparent", func(t *testing.T) {
		ctx := Start(context.Background(), zerolog.Nop(), incoming)
		if got := TraceID(ctx); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
			t.Errorf("got %q", got)
		}
	})

	for _, bad := range []string{
		"",
		"garbage",
		"01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", // unknown version
		"00-4BF92F3577B34DA6A3CE929D0E0E4736-00f067aa0ba902b7-01", // upper case
		"00-00000000000000000000000000000000-00f067aa0ba902b7-01", // zero trace id
		"00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01", // zero span id
	} {
		t.Run("starts a new trace for "+strings.TrimSpace(bad+" (empty)"), func(t *testing.T) {
			id := TraceID(Start(context.Background(), zerolog.Nop(), bad))
			if len(id) != 32 || id == "4bf92f3577b34da6a3ce929d0e0e4736" || strings.Trim(id, "0") == "" {
				t.Errorf("expected a new trace id, got %q", id)
			}
		})
	}

	t.Run("puts trace_id on every line, with the paths", func(t *testing.T) {
		out := &bytes.Buffer{}
		ctx := Start(context.Background(), zerolog.New(out), incoming, "password")
		zerolog.Ctx(ctx).Info().Msg("hi")

		var line map[string]any
		if err := json.Unmarshal(out.Bytes(), &line); err != nil {
			t.Fatal(err)
		}
		if line["trace_id"] != "4bf92f3577b34da6a3ce929d0e0e4736" {
			t.Errorf("got %v", line)
		}
		if p := Paths(ctx); len(p) != 1 || p[0] != "password" {
			t.Errorf("expected the paths, got %v", p)
		}
	})

	t.Run("gives each run its own trace", func(t *testing.T) {
		a := TraceID(Start(context.Background(), zerolog.Nop(), ""))
		b := TraceID(Start(context.Background(), zerolog.Nop(), ""))
		if a == b {
			t.Error("expected different traces")
		}
	})
}

func TestTraceparent(t *testing.T) {
	t.Run("continues the trace with a new span and its flags", func(t *testing.T) {
		got, ok := parseTraceparent(Traceparent(Start(context.Background(), zerolog.Nop(), incoming)))
		if !ok {
			t.Fatal("expected a valid traceparent")
		}
		if got.id != "4bf92f3577b34da6a3ce929d0e0e4736" || got.flags != "00" {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("starts a sampled trace outside one", func(t *testing.T) {
		tp := Traceparent(context.Background())
		got, ok := parseTraceparent(tp)
		if !ok || got.flags != "01" {
			t.Errorf("got %q", tp)
		}
		if TraceID(context.Background()) != "" {
			t.Error("expected no trace id outside one")
		}
	})

	t.Run("uses a new span each call", func(t *testing.T) {
		ctx := Start(context.Background(), zerolog.Nop(), incoming)
		if a, b := Traceparent(ctx), Traceparent(ctx); a == b || strings.Contains(a, "00f067aa0ba902b7") {
			t.Errorf("expected new spans, got %q and %q", a, b)
		}
	})
}
