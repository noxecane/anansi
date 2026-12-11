package tokens

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	stdjson "encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/noxecane/anansi/json"
	"github.com/redis/go-redis/v9"
)

var (
	ErrTokenNotFound = errors.New("the passed token has either expired or never existed")
)

// Store keeps sessions: random tokens that point at data, so a session can be
// changed or ended at any time. A key (e.g. a user ID) can have many live
// sessions at once, one per sign-in.
type Store interface {
	// Commission starts a new session for key holding v and returns its token. The
	// key's other sessions keep working.
	Commission(ctx context.Context, key string, v any, ttl time.Duration) (string, error)
	// Peek loads the session's data into v without changing its lifetime.
	Peek(ctx context.Context, token string, v any) error
	// Extend gives the session a new lifetime counted from now, whatever time it
	// had left, and loads its data into v.
	Extend(ctx context.Context, token string, ttl time.Duration, v any) error
	// Reset replaces the data of every live session of key, keeping their tokens and
	// the time they have left. It does nothing if key has no live session.
	Reset(ctx context.Context, key string, v any) error
	// Decommission ends the session and loads its data into v.
	Decommission(ctx context.Context, token string, v any) error
	// Revoke ends every session of key. It does nothing if key has no live session.
	Revoke(ctx context.Context, key string) error
}

// NewStore keeps sessions on Redis 6.2 or newer. Besides each token, it keeps a
// set of the key's live tokens under "anansi:session:<key>".
func NewStore(r *redis.Client) Store {
	return &store{redis: r}
}

type store struct {
	redis *redis.Client
}

// session is what a token points at. The key lets a token find its index.
type session struct {
	Key   string             `json:"key"`
	Value stdjson.RawMessage `json:"value"`
}

// pruneIndex drops tokens that expired on their own from the index in KEYS[1].
const pruneIndex = `
local function prune(index)
  for _, token in ipairs(redis.call("SMEMBERS", index)) do
    if redis.call("EXISTS", token) == 0 then
      redis.call("SREM", index, token)
    end
  end
end
`

// keepIndexAlive makes the index in KEYS[2] live at least as long as ARGV[ttl].
const keepIndexAlive = `
local function keep_alive(index, ttl)
  if redis.call("PTTL", index) < ttl then
    redis.call("PEXPIRE", index, ttl)
  end
end
`

// KEYS: token, index. ARGV: session, ttl in ms.
var commissionScript = redis.NewScript(pruneIndex + keepIndexAlive + `
local ttl = tonumber(ARGV[2])
prune(KEYS[2])
redis.call("SET", KEYS[1], ARGV[1], "PX", ttl)
redis.call("SADD", KEYS[2], KEYS[1])
keep_alive(KEYS[2], ttl)
`)

// KEYS: token, index. ARGV: ttl in ms. Returns 0 if the token is gone.
var extendScript = redis.NewScript(keepIndexAlive + `
local ttl = tonumber(ARGV[1])
if redis.call("PEXPIRE", KEYS[1], ttl) == 0 then
  return 0
end
keep_alive(KEYS[2], ttl)
return 1
`)

// KEYS: index. ARGV: session.
var resetScript = redis.NewScript(`
for _, token in ipairs(redis.call("SMEMBERS", KEYS[1])) do
  if not redis.call("SET", token, ARGV[1], "KEEPTTL", "XX") then
    redis.call("SREM", KEYS[1], token)
  end
end
`)

// KEYS: index.
var revokeScript = redis.NewScript(`
for _, token in ipairs(redis.call("SMEMBERS", KEYS[1])) do
  redis.call("DEL", token)
end
redis.call("DEL", KEYS[1])
`)

func (s *store) Commission(ctx context.Context, key string, v any, ttl time.Duration) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)

	encoded, err := encode(key, v)
	if err != nil {
		return "", err
	}

	err = commissionScript.Run(ctx, s.redis, []string{token, indexKey(key)}, encoded, ms(ttl)).Err()
	if err != nil && err != redis.Nil {
		return "", err
	}

	return token, nil
}

func (s *store) Peek(ctx context.Context, token string, v any) error {
	_, err := s.load(s.redis.Get(ctx, token), v)
	return err
}

func (s *store) Extend(ctx context.Context, token string, ttl time.Duration, v any) error {
	key, err := s.load(s.redis.Get(ctx, token), v)
	if err != nil {
		return err
	}

	ok, err := extendScript.Run(ctx, s.redis, []string{token, indexKey(key)}, ms(ttl)).Int()
	if err != nil {
		return err
	}
	if ok == 0 {
		return ErrTokenNotFound
	}

	return nil
}

func (s *store) Reset(ctx context.Context, key string, v any) error {
	encoded, err := encode(key, v)
	if err != nil {
		return err
	}

	err = resetScript.Run(ctx, s.redis, []string{indexKey(key)}, encoded).Err()
	if err != nil && err != redis.Nil {
		return err
	}

	return nil
}

func (s *store) Decommission(ctx context.Context, token string, v any) error {
	key, err := s.load(s.redis.GetDel(ctx, token), v)
	if err != nil {
		return err
	}

	return s.redis.SRem(ctx, indexKey(key), token).Err()
}

func (s *store) Revoke(ctx context.Context, key string) error {
	err := revokeScript.Run(ctx, s.redis, []string{indexKey(key)}).Err()
	if err != nil && err != redis.Nil {
		return err
	}

	return nil
}

// load decodes the session a GET or GETDEL returned into v and returns its key.
func (s *store) load(cmd *redis.StringCmd, v any) (string, error) {
	encoded, err := cmd.Bytes()
	if err == redis.Nil {
		return "", ErrTokenNotFound
	}
	if err != nil {
		return "", err
	}

	var sess session
	if err := json.Unmarshal(encoded, &sess); err != nil {
		return "", err
	}

	if err := json.Unmarshal(sess.Value, v); err != nil {
		return "", err
	}

	return sess.Key, nil
}

func encode(key string, v any) (string, error) {
	value, err := json.Marshal(v)
	if err != nil {
		return "", err
	}

	encoded, err := json.Marshal(session{Key: key, Value: value})
	if err != nil {
		return "", err
	}

	return string(encoded), nil
}

func indexKey(key string) string {
	return "anansi:session:" + key
}

func ms(d time.Duration) string {
	return strconv.FormatInt(d.Milliseconds(), 10)
}
