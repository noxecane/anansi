// Package jwt encrypts data as a JWT (JWE, dir + A256GCM) in the same format as
// octonet, so Go and Node services read each other's tokens.
package jwt

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/go-jose/go-jose/v3"
	"github.com/go-jose/go-jose/v3/jwt"
)

var (
	ErrJWTExpired   = errors.New("token has expired")
	ErrInvalidToken = errors.New("token is an invalid")
)

// customClaim is where the data lives among the token's claims.
const customClaim = "urn:custom:claim"

// Keys finds the secret for a token's key id (kid). It returns nil when there's
// no secret for it.
type Keys func(kid string) []byte

// Key decodes with a single secret, whatever key id the token carries.
func Key(secret []byte) Keys {
	return func(string) []byte { return secret }
}

// KeyMap decodes with the secret for the token's key id. A token without a key id,
// or with one not in keys, fails like a bad token.
func KeyMap(keys map[string][]byte) Keys {
	return func(kid string) []byte {
		if kid == "" {
			return nil
		}
		return keys[kid]
	}
}

// Encode encrypts v as a JWT that expires after ttl, rounded up to whole seconds.
// kid names the secret in the token's header so a decoder holding several keys
// knows which one to use; pass "" for none. The secret must be 32 bytes.
func Encode(secret []byte, ttl time.Duration, v any, kid string) (string, error) {
	enc, err := jose.NewEncrypter(
		jose.A256GCM,
		jose.Recipient{Algorithm: jose.DIRECT, Key: secret, KeyID: kid},
		nil,
	)
	if err != nil {
		return "", err
	}

	now := time.Now()
	expiry := now.Add(ttl)
	if expiry.Nanosecond() > 0 {
		expiry = expiry.Truncate(time.Second).Add(time.Second)
	}

	return jwt.Encrypted(enc).
		Claims(jwt.Claims{IssuedAt: jwt.NewNumericDate(now), Expiry: jwt.NewNumericDate(expiry)}).
		Claims(map[string]any{customClaim: v}).
		CompactSerialize()
}

// Decode decrypts a token made by Encode (or octonet's encode), checks it hasn't
// expired and decodes its data into v. It returns the token's key id, which is
// authenticated along with the data.
func Decode(keys Keys, token string, v any) (string, error) {
	tok, err := jwt.ParseEncrypted(token)
	if err != nil {
		return "", ErrInvalidToken
	}

	var kid string
	if len(tok.Headers) > 0 {
		kid = tok.Headers[0].KeyID
	}

	secret := keys(kid)
	if secret == nil {
		return "", ErrInvalidToken
	}

	var std jwt.Claims
	var custom map[string]json.RawMessage
	if err := tok.Claims(secret, &std, &custom); err != nil {
		return "", ErrInvalidToken
	}

	if err := std.ValidateWithLeeway(jwt.Expected{Time: time.Now()}, 0); err != nil {
		if err == jwt.ErrExpired {
			return "", ErrJWTExpired
		}
		return "", err
	}

	if raw, ok := custom[customClaim]; ok {
		if err := json.Unmarshal(raw, v); err != nil {
			return "", err
		}
	}

	return kid, nil
}
