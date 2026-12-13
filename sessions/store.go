package sessions

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/noxecane/anansi/tokens"
)

var ClearCookie struct{}

const (
	DefaultSessionKey      = "anansi_session"
	DefaultSessionDuration = time.Hour
)

var (
	// ErrHeaderFormat is returned when the authorization header doesn't
	// contain 2 fields separated by whitespace.
	ErrHeaderFormat = errors.New("incorrect authorization header format")
	// ErrEmptyHeader is returned when the authorization header is not set
	ErrEmptyHeader = errors.New("empty authorization header")
	// ErrUnsupportedScheme is returned when the scheme is not bearer
	ErrUnsupportedScheme = errors.New("unsupported authorization scheme")
	// ErrEmptyAuthCookie is returned when the authentication cookie is not set
	ErrEmptyAuthCookie = errors.New("no cookie set for session")
)

// Manager carries user sessions in a cookie or a bearer Authorization header.
type Manager struct {
	store         tokens.Store
	isProd        bool
	cookieKey     string
	cookieTimeout time.Duration
	bearerTimeout time.Duration
}

// Config defines particular controls for session management
type Config struct {
	// Signals whether the app is running in a production environment
	IsProduction bool
	// How long bearer sessions should last. Defaults to DefaultSessionDuration
	BearerDuration time.Duration
	// The name of the server cookie the session token is written to
	CookieKey string
	// How long cookie sessions should last. Defaults to Config.BearerDuration
	CookieDuration time.Duration
}

func NewManager(store tokens.Store, config Config) *Manager {
	if config.BearerDuration == 0 {
		config.BearerDuration = DefaultSessionDuration
	}

	if config.CookieDuration == 0 {
		config.CookieDuration = config.BearerDuration
	}

	if config.CookieKey == "" {
		config.CookieKey = DefaultSessionKey
	}

	return &Manager{
		store:         store,
		isProd:        config.IsProduction,
		cookieKey:     config.CookieKey,
		cookieTimeout: config.CookieDuration,
		bearerTimeout: config.BearerDuration,
	}
}

// NewSession starts a new stateful session for key (e.g. a user ID) and returns
// its token. The key's other sessions, say on another device, keep working.
func (m *Manager) NewSession(ctx context.Context, key string, v any) (string, error) {
	return m.store.Commission(ctx, key, v, m.cookieTimeout)
}

// ToCookie writes a session token to an HTTP cookie
func (m *Manager) ToCookie(w http.ResponseWriter, token string, path string) {
	ck := &http.Cookie{Name: m.cookieKey, Value: token, Path: path}
	http.SetCookie(w, m.secure(ck))
}

// ToAuth writes a session token to the Authorization header as a bearer token
func (m *Manager) ToAuth(w http.ResponseWriter, token string) {
	w.Header().Set("Authorization", "Bearer "+token)
}

// FromCookie loads a session from the request's cookie
func (m *Manager) FromCookie(r *http.Request, v any) error {
	ck, _ := r.Cookie(m.cookieKey)
	if ck == nil {
		return ErrEmptyAuthCookie
	}
	return m.store.Extend(r.Context(), ck.Value, m.cookieTimeout, v)
}

// FromAuth loads a session from a bearer Authorization header
func (m *Manager) FromAuth(r *http.Request, v any) error {
	scheme, token, err := getAuthorization(r)
	if err != nil {
		return err
	}

	if scheme != "bearer" {
		return ErrUnsupportedScheme
	}

	return m.store.Extend(r.Context(), token, m.bearerTimeout, v)
}

// Load attempts to load a session from either Authorization header or cookie
func (m *Manager) Load(r *http.Request, v any) error {
	err := m.FromAuth(r, v)
	switch err {
	case ErrEmptyHeader:
		return m.FromCookie(r, v)
	case nil:
		return nil
	default:
		// Try cookie fallback for other auth errors
		if cookieErr := m.FromCookie(r, v); cookieErr == nil {
			return nil
		}
		// Return original auth error if cookie also fails
		return err
	}
}

// Resolver finds the request's user from its session, for api.Receive. A request
// without a usable session has no user; only failures like an unreachable store
// are errors.
func Resolver[U any](m *Manager) func(*http.Request) (*U, error) {
	return func(r *http.Request) (*U, error) {
		var u U
		err := m.Load(r, &u)
		switch {
		case err == nil:
			return &u, nil
		case errors.Is(err, ErrEmptyHeader),
			errors.Is(err, ErrEmptyAuthCookie),
			errors.Is(err, ErrHeaderFormat),
			errors.Is(err, ErrUnsupportedScheme),
			errors.Is(err, tokens.ErrTokenNotFound):
			return nil, nil
		default:
			return nil, err
		}
	}
}

// LogoutCookie clears the authentication cookie
func (m *Manager) LogoutCookie(r *http.Request, w http.ResponseWriter) error {
	ck, _ := r.Cookie(m.cookieKey)
	if ck == nil {
		return ErrEmptyAuthCookie
	}

	err := m.store.Decommission(r.Context(), ck.Value, &ClearCookie)
	if err != nil {
		return err
	}

	ck = &http.Cookie{
		Name:    m.cookieKey,
		Value:   "",
		Path:    "/",
		Expires: time.Unix(0, 0),
		MaxAge:  -1,
	}

	http.SetCookie(w, m.secure(ck))

	return nil
}

// LogoutAuth ends the session of a bearer Authorization header
func (m *Manager) LogoutAuth(r *http.Request) error {
	scheme, token, err := getAuthorization(r)
	if err != nil {
		return err
	}

	if scheme != "bearer" {
		return ErrUnsupportedScheme
	}

	return m.store.Decommission(r.Context(), token, &ClearCookie)
}

func getAuthorization(r *http.Request) (string, string, error) {
	authHeader := r.Header.Get("Authorization")

	if authHeader == "" {
		return "", "", ErrEmptyHeader
	}

	splitAuth := strings.Fields(authHeader)

	if len(splitAuth) != 2 {
		return "", "", ErrHeaderFormat
	}

	return strings.ToLower(splitAuth[0]), splitAuth[1], nil
}

// secure keeps a session cookie away from scripts (HttpOnly) and, in production,
// to HTTPS and same-site requests.
func (m *Manager) secure(ck *http.Cookie) *http.Cookie {
	ck.HttpOnly = true
	ck.Secure = m.isProd
	if m.isProd {
		ck.SameSite = http.SameSiteLaxMode
	}
	return ck
}
