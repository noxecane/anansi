package loki

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

type push struct {
	Streams []stream `json:"streams"`
}

// fakeLoki records pushes, answering with status.
type fakeLoki struct {
	*httptest.Server
	mu     sync.Mutex
	status int
	pushes chan push
}

func newFakeLoki(t *testing.T) *fakeLoki {
	t.Helper()
	f := &fakeLoki{status: http.StatusNoContent, pushes: make(chan push, 100)}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/loki/api/v1/push" {
			t.Errorf("pushed to %s", r.URL.Path)
		}
		var p push
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Error(err)
		}
		f.mu.Lock()
		status := f.status
		f.mu.Unlock()
		w.WriteHeader(status)
		if status < 300 {
			f.pushes <- p
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeLoki) setStatus(status int) {
	f.mu.Lock()
	f.status = status
	f.mu.Unlock()
}

func (f *fakeLoki) next(t *testing.T) push {
	t.Helper()
	select {
	case p := <-f.pushes:
		return p
	case <-time.After(2 * time.Second):
		t.Fatal("expected a push")
		return push{}
	}
}

func lines(p push) []string {
	var out []string
	for _, s := range p.Streams {
		for _, v := range s.Values {
			out = append(out, v[1])
		}
	}
	return out
}

func write(w *Writer, level zerolog.Level, n int) {
	for i := 0; i < n; i++ {
		_, _ = w.WriteLevel(level, []byte(`{"n":`+strconv.Itoa(i)+"}\n"))
	}
}

func TestWriter(t *testing.T) {
	t.Run("sends a batch as soon as it's full", func(t *testing.T) {
		loki := newFakeLoki(t)
		w := New(Config{URL: loki.URL, BatchSize: 3, Interval: time.Hour})
		defer w.Close(context.Background())

		write(w, zerolog.InfoLevel, 3)
		if got := lines(loki.next(t)); len(got) != 3 || got[0] != `{"n":0}` {
			t.Errorf("expected the 3 lines without newlines, got %v", got)
		}
	})

	t.Run("sends what's waiting every interval", func(t *testing.T) {
		loki := newFakeLoki(t)
		w := New(Config{URL: loki.URL, Interval: 20 * time.Millisecond})
		defer w.Close(context.Background())

		write(w, zerolog.InfoLevel, 1)
		if got := lines(loki.next(t)); len(got) != 1 {
			t.Errorf("expected 1 line, got %v", got)
		}
	})

	t.Run("labels a stream per level", func(t *testing.T) {
		loki := newFakeLoki(t)
		w := New(Config{URL: loki.URL, Labels: map[string]string{"service": "billing"}, Interval: time.Hour})

		log := zerolog.New(zerolog.MultiLevelWriter(io.Discard, w))
		log.Info().Msg("fine")
		log.Error().Msg("broken")
		log.Log().Msg("plain")
		w.Close(context.Background())

		p := loki.next(t)
		got := map[string]int{}
		for _, s := range p.Streams {
			if s.Stream["service"] != "billing" {
				t.Errorf("expected the service label, got %v", s.Stream)
			}
			got[s.Stream["level"]] += len(s.Values)
			for _, v := range s.Values {
				if ns, err := strconv.ParseInt(v[0], 10, 64); err != nil || time.Since(time.Unix(0, ns)) > time.Minute {
					t.Errorf("expected a recent nanosecond timestamp, got %q", v[0])
				}
			}
		}
		if got["info"] != 2 || got["error"] != 1 {
			t.Errorf("expected 2 info (one without a level) and 1 error, got %v", got)
		}
	})

	t.Run("sends what's left on Close", func(t *testing.T) {
		loki := newFakeLoki(t)
		w := New(Config{URL: loki.URL, Interval: time.Hour})

		write(w, zerolog.InfoLevel, 5)
		w.Close(context.Background())

		if got := lines(loki.next(t)); len(got) != 5 {
			t.Errorf("expected 5 lines, got %d", len(got))
		}
	})

	t.Run("drops the oldest lines past MaxQueue", func(t *testing.T) {
		w := New(Config{URL: "http://loki.invalid", BatchSize: 10, MaxQueue: 10, Interval: time.Hour})
		// stop the sender without sending, so lines only queue
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		w.Close(ctx)

		write(w, zerolog.InfoLevel, 15)
		if len(w.queue) != 10 || w.queue[0].line != `{"n":5}` {
			t.Errorf("expected lines 5 to 14, got %d starting with %s", len(w.queue), w.queue[0].line)
		}
	})

	t.Run("reports an outage once, and the recovery", func(t *testing.T) {
		loki := newFakeLoki(t)
		loki.setStatus(http.StatusServiceUnavailable)
		w := New(Config{URL: loki.URL, Interval: time.Hour})
		var report bytes.Buffer
		w.report = &report
		defer w.Close(context.Background())

		for i := 0; i < 3; i++ {
			write(w, zerolog.InfoLevel, 1)
			w.Flush(context.Background())
		}
		if n := strings.Count(report.String(), "dropping logs"); n != 1 {
			t.Errorf("expected the outage reported once, got %d times: %s", n, report.String())
		}

		loki.setStatus(http.StatusNoContent)
		write(w, zerolog.InfoLevel, 1)
		w.Flush(context.Background())
		if !strings.Contains(report.String(), "reaching Loki") {
			t.Errorf("expected the recovery reported, got %s", report.String())
		}
		if got := lines(loki.next(t)); len(got) != 1 {
			t.Errorf("expected only the line written after recovery, got %v", got)
		}
	})

	t.Run("ships nothing without a URL", func(t *testing.T) {
		w := New(Config{})
		if w != nil {
			t.Fatal("expected no writer")
		}

		log := zerolog.New(zerolog.MultiLevelWriter(io.Discard, w))
		log.Info().Msg("fine")
		w.Flush(context.Background())
		w.Close(context.Background())
	})
}
