// Package ajax calls other services. Every request carries a service token that
// names this service and the user it acts for, which api.Receive reads on the
// other side, and a traceparent that continues the trace of the work making it.
package ajax

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/noxecane/anansi/api"
	"github.com/noxecane/anansi/internal/caller"
	"github.com/noxecane/anansi/json"
	"github.com/noxecane/anansi/jwt"
	"github.com/noxecane/anansi/logs"
	"github.com/rs/zerolog"
)

// Config says how a Client signs its requests.
type Config struct {
	// Service is this service's name. Tokens carry it, and it is their key id,
	// so receivers pick this service's key with it (see jwt.KeyMap).
	Service string
	// Scheme of service tokens, as in "Authorization: <Scheme> <token>".
	Scheme string
	// Key is this service's 32-byte secret.
	Key []byte
	// Duration is how long a token lives. Each request gets a fresh token, so it
	// only has to outlast transit and clock skew. Defaults to 10s.
	Duration time.Duration
}

// Client is an http.Client for calling other services. Use a plain http.Client
// for anything else, so service tokens never reach third parties.
type Client struct {
	http.Client
	config Config
}

// NewClient creates a client whose requests act for the user of the request
// being handled, as api.Receive put it in the request's context. Requests made
// outside one act for no user.
func NewClient(config Config) *Client {
	if config.Service == "" || config.Scheme == "" || len(config.Key) == 0 {
		panic(errors.New("ajax: Service, Scheme and Key are required"))
	}
	if config.Duration == 0 {
		config.Duration = 10 * time.Second
	}

	return newClient(config, signer{config: config, base: http.DefaultTransport})
}

// For returns a client whose requests act for user, whatever request is being
// handled; nil means no user. c is unchanged.
func (c *Client) For(user any) *Client {
	return newClient(c.config, signer{config: c.config, base: http.DefaultTransport, fixed: true, user: user})
}

func newClient(config Config, s signer) *Client {
	return &Client{
		config: config,
		Client: http.Client{Transport: s, CheckRedirect: sameHost},
	}
}

// sameHost refuses redirects to another host, which would otherwise get a
// service token too.
func sameHost(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("ajax: stopped after 10 redirects")
	}
	if req.URL.Host != via[0].URL.Host {
		return fmt.Errorf("ajax: refused redirect to another host %q", req.URL.Host)
	}
	return nil
}

type claims struct {
	Service string `json:"service"`
	User    any    `json:"user,omitempty"`
}

// signer adds a fresh service token to each request it sends, redirects included.
type signer struct {
	config Config
	base   http.RoundTripper
	// fixed means user replaces the context's user
	fixed bool
	user  any
}

func (s signer) RoundTrip(req *http.Request) (*http.Response, error) {
	user := s.user
	if !s.fixed {
		user = caller.From(req.Context()).User
	}

	token, err := jwt.Encode(s.config.Key, s.config.Duration, claims{s.config.Service, user}, s.config.Service)
	if err != nil {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, fmt.Errorf("ajax: could not create service token: %w", err)
	}

	// a RoundTripper mustn't change the request it's given
	signed := req.Clone(req.Context())
	signed.Header.Set("Authorization", s.config.Scheme+" "+token)
	signed.Header.Set(logs.TraceparentHeader, logs.Traceparent(req.Context()))

	log := zerolog.Ctx(req.Context())
	if log.GetLevel() == zerolog.Disabled {
		return s.base.RoundTrip(signed)
	}

	paths := logs.Paths(req.Context())
	var body []byte
	if signed.Body != nil && logs.IsJSON(signed.Header) {
		if body, err = readAll(&signed.Body); err != nil {
			return nil, err
		}
	}
	out := logs.Outgoing(signed, body, paths)

	res, err := s.base.RoundTrip(signed)
	if err != nil {
		log.Error().Interface("axios_req", out).Interface("err", logs.Err(err, nil)).Msg("")
		return nil, err
	}

	// one line per call, once it's answered
	var resBody []byte
	if logs.IsJSON(res.Header) {
		if resBody, err = readAll(&res.Body); err != nil {
			return nil, err
		}
	}

	event := log.Info()
	if res.StatusCode >= 400 {
		event = log.Error()
	}
	event.Interface("axios_req", out).
		Interface("axios_res", logs.Response(res.StatusCode, res.Header, resBody, paths)).
		Msg("")

	return res, nil
}

// readAll reads a body for the log and puts back a copy to be read again.
func readAll(body *io.ReadCloser) ([]byte, error) {
	b, err := io.ReadAll(*body)
	(*body).Close()
	if err != nil {
		return nil, err
	}
	*body = io.NopCloser(bytes.NewReader(b))
	return b, nil
}

// GetErr returns the api.Err in res if it failed (status 400 or above), else nil.
func GetErr(res *http.Response) error {
	if res.StatusCode < 400 {
		return nil
	}

	var err api.Err
	if err := json.NewDecoder(res.Body).Decode(&err); err != nil {
		return err
	}
	return err
}

// GetResponse decodes the JSON body of res into v.
func GetResponse(res *http.Response, v any) error {
	return json.NewDecoder(res.Body).Decode(v)
}
