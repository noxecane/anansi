// Package logs writes the log fields Go and Node services share, in octonet's
// shapes: req and res for requests a service handles, axios_req and axios_res
// for calls it makes, and err. Credentials, query values and the body fields an
// app names are redacted, so the same Loki search works across services and no
// secrets reach the logs.
package logs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/rs/zerolog"
)

// Redacted replaces the values at an app's redaction paths. Every redaction
// starts with "[REDACTED", so one search finds them all.
const Redacted = "[REDACTED]"

type pathsKey struct{}

// With returns ctx carrying a copy of logger, and the body paths every line
// written through it redacts, e.g. "password" or "card.number". A path matches
// at any depth.
func With(ctx context.Context, logger zerolog.Logger, paths ...string) context.Context {
	// a copy per context, so UpdateContext on it doesn't race with other requests
	l := logger.With().Logger()
	return context.WithValue(l.WithContext(ctx), pathsKey{}, paths)
}

// Paths returns the redaction paths With put in ctx.
func Paths(ctx context.Context) []string {
	paths, _ := ctx.Value(pathsKey{}).([]string)
	return paths
}

// Fingerprint hides a credential behind the first 8 hex characters of its
// SHA-256, e.g. "[REDACTED sha256:3f9a1c2e]": enough to tell whether two
// requests used the same token, or find a leaked one, without revealing it. Only
// use it on high-entropy secrets; a password's hash can be brute-forced.
func Fingerprint(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return "[REDACTED sha256:" + hex.EncodeToString(sum[:])[:8] + "]"
}

// "Bearer abc" → "Bearer [REDACTED sha256:…]", keeping the scheme
func redactAuthorization(v string) string {
	scheme, credential, ok := strings.Cut(strings.TrimSpace(v), " ")
	credential = strings.TrimSpace(credential)
	if !ok || credential == "" {
		return Fingerprint(v)
	}
	return scheme + " " + Fingerprint(credential)
}

// "a=1; b=2" → "a=[REDACTED sha256:…]; b=[REDACTED sha256:…]", keeping names
func redactCookie(v string) string {
	pairs := strings.Split(v, ";")
	for i, pair := range pairs {
		if name, value, ok := strings.Cut(pair, "="); ok {
			pairs[i] = name + "=" + Fingerprint(strings.TrimSpace(value))
		}
	}
	return strings.Join(pairs, ";")
}

// "sid=abc; Path=/; HttpOnly" → "sid=[REDACTED sha256:…]; Path=/; HttpOnly"
func redactSetCookie(v string) string {
	cookie, attributes, ok := strings.Cut(v, ";")
	if !ok {
		return redactCookie(cookie)
	}
	return redactCookie(cookie) + ";" + attributes
}

var credentialHeaders = map[string]func(string) string{
	"authorization":       redactAuthorization,
	"proxy-authorization": redactAuthorization,
	"cookie":              redactCookie,
	"set-cookie":          redactSetCookie,
}

// Headers copies h with lowercase names, a string per header (a list when it
// repeats), and credentials (Authorization, Proxy-Authorization, Cookie,
// Set-Cookie) fingerprinted.
func Headers(h http.Header) map[string]any {
	out := make(map[string]any, len(h))
	for name, values := range h {
		name = strings.ToLower(name)
		redact := credentialHeaders[name]

		copied := make([]string, len(values))
		for i, v := range values {
			if redact != nil {
				v = redact(v)
			}
			copied[i] = v
		}

		if len(copied) == 1 {
			out[name] = copied[0]
		} else {
			out[name] = copied
		}
	}
	return out
}

// URL writes u with every query value fingerprinted, since tokens end up in
// query strings.
func URL(u *url.URL) string {
	if u.RawQuery == "" {
		return u.String()
	}

	query := u.Query()
	names := make([]string, 0, len(query))
	for name := range query {
		names = append(names, name)
	}
	sort.Strings(names)

	var parts []string
	for _, name := range names {
		for _, v := range query[name] {
			if v != "" {
				v = Fingerprint(v)
			}
			parts = append(parts, url.QueryEscape(name)+"="+v)
		}
	}

	copied := *u
	copied.RawQuery = strings.Join(parts, "&")
	return copied.String()
}

// IsJSON reports whether h describes a JSON body.
func IsJSON(h http.Header) bool {
	return strings.Contains(h.Get("Content-Type"), "json")
}

// JSON returns the JSON in raw with the values at paths replaced by Redacted,
// at any depth; nil when raw isn't JSON.
func JSON(raw []byte, paths []string) json.RawMessage {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var v any
	if err := dec.Decode(&v); err != nil {
		return nil
	}

	return marshal(v, paths)
}

// Value returns v as JSON with the values at paths replaced by Redacted; nil
// when v can't be written as JSON.
func Value(v any, paths []string) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return JSON(raw, paths)
}

func marshal(v any, paths []string) json.RawMessage {
	split := make([][]string, len(paths))
	for i, p := range paths {
		split[i] = strings.Split(p, ".")
	}
	redact(v, split)

	out, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return out
}

func redact(v any, paths [][]string) {
	switch node := v.(type) {
	case map[string]any:
		for _, path := range paths {
			redactPath(node, path)
		}
		for _, child := range node {
			redact(child, paths)
		}
	case []any:
		for _, child := range node {
			redact(child, paths)
		}
	}
}

func redactPath(node map[string]any, path []string) {
	for i, name := range path {
		v, ok := node[name]
		if !ok {
			return
		}
		if i == len(path)-1 {
			node[name] = Redacted
			return
		}
		if node, ok = v.(map[string]any); !ok {
			return
		}
	}
}

// Request is the req field of a request a service handles: method, url,
// headers, remoteAddress and its JSON body, redacted. The address is the
// client's as a chi ClientIPFrom* middleware found it, else the connection's.
func Request(r *http.Request, body []byte, paths []string) map[string]any {
	address := middleware.GetClientIP(r.Context())
	if address == "" {
		address, _, _ = net.SplitHostPort(r.RemoteAddr)
	}

	req := map[string]any{
		"method":        r.Method,
		"url":           URL(r.URL),
		"headers":       Headers(r.Header),
		"remoteAddress": address,
	}
	if b := JSON(body, paths); b != nil {
		req["body"] = b
	}
	return req
}

// Response is the res (or axios_res) field: statusCode, headers and the JSON
// body, redacted.
func Response(status int, header http.Header, body []byte, paths []string) map[string]any {
	res := map[string]any{
		"statusCode": status,
		"headers":    Headers(header),
	}
	if b := JSON(body, paths); b != nil {
		res["body"] = b
	}
	return res
}

// Outgoing is the axios_req field of a call to another service: method, url,
// headers and its JSON body as data, redacted.
func Outgoing(r *http.Request, body []byte, paths []string) map[string]any {
	req := map[string]any{
		"method":  r.Method,
		"url":     URL(r.URL),
		"headers": Headers(r.Header),
	}
	if b := JSON(body, paths); b != nil {
		req["data"] = b
	}
	return req
}

// Err is the err field: message, name (the Go type) and the stack, if given.
func Err(err error, stack []byte) map[string]any {
	field := map[string]any{
		"message": err.Error(),
		"name":    fmt.Sprintf("%T", err),
	}
	if len(stack) > 0 {
		field["stack"] = string(stack)
	}
	return field
}
