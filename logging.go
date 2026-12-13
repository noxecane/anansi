package anansi

import (
	"io"
	"os"
	"regexp"

	"github.com/rs/zerolog"
)

var DumpLog = regexp.MustCompile("(?i)kube-probe|prometheus")

// NewLogger writes JSON lines to stdout, and to any extra writers, e.g. a
// loki.Writer, each line with the service and host.
func NewLogger(service string, extra ...io.Writer) zerolog.Logger {
	host, err := os.Hostname()
	if err != nil {
		panic(err)
	}

	out := io.Writer(os.Stdout)
	if len(extra) > 0 {
		out = zerolog.MultiLevelWriter(append([]io.Writer{os.Stdout}, extra...)...)
	}

	return zerolog.
		New(out).
		With().
		Timestamp().
		Str("service", service).
		Str("host", host).
		Logger()
}
