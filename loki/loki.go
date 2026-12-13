// Package loki ships log lines to Grafana Loki, the way octonet does: in
// batches, in the background, one request at a time, labelled with the line's
// level. It never blocks or fails the app; stdout stays the record.
package loki

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
)

// Config says where and how to ship.
type Config struct {
	// URL of Loki, e.g. http://10.0.0.2:3100. When empty nothing is shipped, so
	// os.Getenv("LOKI_URL") can be passed as is.
	URL string
	// Labels on every line, e.g. {"service": "billing"}. Keep them few and
	// fixed: Loki indexes every distinct value, so ids belong in the line.
	Labels map[string]string
	// BatchSize sends a batch once it has this many lines. Defaults to 100.
	BatchSize int
	// Interval sends whatever is waiting this often. Defaults to 1s.
	Interval time.Duration
	// MaxQueue is how many lines wait at most; past it the oldest are dropped.
	// Defaults to 10,000.
	MaxQueue int
	// Timeout is how long to wait for Loki before dropping a batch. Defaults to 5s.
	Timeout time.Duration
}

type entry struct {
	level string
	time  time.Time
	line  string
}

// Writer is a zerolog.LevelWriter that ships what it's given to Loki. A nil
// Writer, from an empty URL, ships nothing.
type Writer struct {
	config   Config
	endpoint string
	client   *http.Client
	report   io.Writer // where outages are reported, os.Stderr

	mu      sync.Mutex
	queue   []entry
	wake    chan struct{}
	stop    chan struct{}
	stopped chan struct{}
	closing sync.Once

	sending sync.Mutex // one request at a time
	failing bool
}

// New starts a Writer. Pass it to zerolog next to stdout, e.g.
// zerolog.MultiLevelWriter(os.Stdout, w), and Close it before the app exits.
func New(config Config) *Writer {
	if config.URL == "" {
		return nil
	}
	if config.BatchSize <= 0 {
		config.BatchSize = 100
	}
	if config.Interval <= 0 {
		config.Interval = time.Second
	}
	if config.MaxQueue < config.BatchSize {
		config.MaxQueue = max(10_000, config.BatchSize)
	}
	if config.Timeout <= 0 {
		config.Timeout = 5 * time.Second
	}

	w := &Writer{
		config:   config,
		endpoint: strings.TrimRight(config.URL, "/") + "/loki/api/v1/push",
		client:   &http.Client{Timeout: config.Timeout},
		report:   os.Stderr,
		wake:     make(chan struct{}, 1),
		stop:     make(chan struct{}),
		stopped:  make(chan struct{}),
	}
	go w.run()
	return w
}

// Write queues a line without a level.
func (w *Writer) Write(p []byte) (int, error) {
	return w.WriteLevel(zerolog.NoLevel, p)
}

// WriteLevel queues a line under its level's label. It never blocks on Loki.
func (w *Writer) WriteLevel(level zerolog.Level, p []byte) (int, error) {
	if w == nil {
		return len(p), nil
	}

	name := level.String()
	if level == zerolog.NoLevel || name == "" {
		name = "info"
	}
	// zerolog reuses p, so keep a copy
	e := entry{level: name, time: time.Now(), line: string(bytes.TrimRight(p, "\n"))}

	w.mu.Lock()
	w.queue = append(w.queue, e)
	if over := len(w.queue) - w.config.MaxQueue; over > 0 {
		w.queue = w.queue[over:]
	}
	full := len(w.queue) >= w.config.BatchSize
	w.mu.Unlock()

	if full {
		select {
		case w.wake <- struct{}{}:
		default:
		}
	}
	return len(p), nil
}

// Flush sends everything written so far, or gives up when ctx is done.
func (w *Writer) Flush(ctx context.Context) {
	if w == nil {
		return
	}
	for ctx.Err() == nil && w.send(ctx) {
	}
}

// Close stops shipping after sending what's left, waiting until ctx is done.
func (w *Writer) Close(ctx context.Context) {
	if w == nil {
		return
	}
	w.closing.Do(func() { close(w.stop) })
	<-w.stopped
	w.Flush(ctx)
}

func (w *Writer) run() {
	defer close(w.stopped)

	ticker := time.NewTicker(w.config.Interval)
	defer ticker.Stop()

	for {
		select {
		case <-w.stop:
			return
		case <-ticker.C:
			// everything that's waiting, a batch at a time
			for w.send(context.Background()) {
			}
		case <-w.wake:
			for w.full() && w.send(context.Background()) {
			}
		}
	}
}

func (w *Writer) full() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.queue) >= w.config.BatchSize
}

// send pushes one batch, reporting whether there was one.
func (w *Writer) send(ctx context.Context) bool {
	w.sending.Lock()
	defer w.sending.Unlock()

	w.mu.Lock()
	n := min(len(w.queue), w.config.BatchSize)
	batch := w.queue[:n:n]
	w.queue = w.queue[n:]
	w.mu.Unlock()

	if n == 0 {
		return false
	}

	w.done(w.push(ctx, batch))
	return true
}

type stream struct {
	Stream map[string]string `json:"stream"`
	Values [][2]string       `json:"values"`
}

func (w *Writer) push(ctx context.Context, batch []entry) error {
	// one stream per level
	byLevel := map[string]*stream{}
	var streams []*stream
	for _, e := range batch {
		s, ok := byLevel[e.level]
		if !ok {
			labels := make(map[string]string, len(w.config.Labels)+1)
			for k, v := range w.config.Labels {
				labels[k] = v
			}
			labels["level"] = e.level
			s = &stream{Stream: labels}
			byLevel[e.level] = s
			streams = append(streams, s)
		}
		s.Values = append(s.Values, [2]string{strconv.FormatInt(e.time.UnixNano(), 10), e.line})
	}

	body, err := json.Marshal(map[string]any{"streams": streams})
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	res, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)

	if res.StatusCode >= 300 {
		return fmt.Errorf("Loki responded with %d", res.StatusCode)
	}
	return nil
}

// done reports an outage once when it starts, and once when it ends. A failed
// batch is dropped, not retried.
func (w *Writer) done(err error) {
	switch {
	case err != nil && !w.failing:
		w.failing = true
		fmt.Fprintf(w.report, "anansi: dropping logs, can't reach Loki at %s (%v). Logs still go to stdout; this is reported once until Loki recovers\n", w.endpoint, err)
	case err == nil && w.failing:
		w.failing = false
		fmt.Fprintf(w.report, "anansi: logs are reaching Loki at %s again\n", w.endpoint)
	}
}
