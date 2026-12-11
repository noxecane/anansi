package tokens

import (
	"context"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

var testStore Store
var client *redis.Client
var ctx = context.Background()

type profile struct {
	Name string `json:"name"`
	Role string `json:"role"`
}

// newRedisClient connects to REDIS_TEST_URL, defaulting to db 15 on a local
// Redis without a password. Tests only touch keys they create.
func newRedisClient() (*redis.Client, error) {
	url := os.Getenv("REDIS_TEST_URL")
	if url == "" {
		url = "redis://localhost:6379/15"
	}

	opts, err := redis.ParseURL(url)
	if err != nil {
		return nil, err
	}
	client := redis.NewClient(opts)

	// test the connection
	_, err = client.Ping(ctx).Result()

	return client, err
}

func testKey(t *testing.T, name string) string {
	t.Helper()
	key := "tokens:" + t.Name() + ":" + name
	t.Cleanup(func() { _ = testStore.Revoke(ctx, key) })
	return key
}

func TestMain(m *testing.M) {
	var err error
	client, err = newRedisClient()
	if err != nil {
		panic(err)
	}

	testStore = NewStore(client)

	os.Exit(m.Run())
}

func commission(t *testing.T, key string, v any, ttl time.Duration) string {
	t.Helper()
	token, err := testStore.Commission(ctx, key, v, ttl)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func expectGone(t *testing.T, token string) {
	t.Helper()
	if err := testStore.Peek(ctx, token, &profile{}); err != ErrTokenNotFound {
		t.Errorf("expected ErrTokenNotFound, got %v", err)
	}
}

func expectName(t *testing.T, token, name string) {
	t.Helper()
	var p profile
	if err := testStore.Peek(ctx, token, &p); err != nil {
		t.Fatal(err)
	}
	if p.Name != name {
		t.Errorf("expected name %q, got %q", name, p.Name)
	}
}

func TestCommission(t *testing.T) {
	t.Run("returns 32 random bytes as hex", func(t *testing.T) {
		token := commission(t, testKey(t, "user-1"), profile{Name: "Ada"}, time.Minute)
		if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(token) {
			t.Errorf("expected 64 hex characters, got %q", token)
		}
	})

	t.Run("gives every sign-in its own token and keeps the others", func(t *testing.T) {
		phone := commission(t, testKey(t, "user-2"), profile{Name: "phone"}, time.Minute)
		laptop := commission(t, testKey(t, "user-2"), profile{Name: "laptop"}, time.Minute)

		if phone == laptop {
			t.Fatal("expected different tokens for the same key")
		}
		expectName(t, phone, "phone")
		expectName(t, laptop, "laptop")
	})

	t.Run("keeps the index alive as long as its longest session", func(t *testing.T) {
		commission(t, testKey(t, "user-3"), profile{}, time.Minute)
		commission(t, testKey(t, "user-3"), profile{}, 10*time.Second)

		ttl, err := client.PTTL(ctx, indexKey(testKey(t, "user-3"))).Result()
		if err != nil {
			t.Fatal(err)
		}
		if ttl < 50*time.Second {
			t.Errorf("expected the index to live about a minute, got %v", ttl)
		}
	})

	t.Run("drops sessions that expired on their own from the index", func(t *testing.T) {
		commission(t, testKey(t, "user-4"), profile{}, 100*time.Millisecond)
		time.Sleep(200 * time.Millisecond)
		live := commission(t, testKey(t, "user-4"), profile{}, time.Minute)

		members, err := client.SMembers(ctx, indexKey(testKey(t, "user-4"))).Result()
		if err != nil {
			t.Fatal(err)
		}
		if len(members) != 1 || members[0] != live {
			t.Errorf("expected only the live token in the index, got %v", members)
		}
	})
}

func TestPeek(t *testing.T) {
	t.Run("doesn't change the lifetime", func(t *testing.T) {
		token := commission(t, testKey(t, "user"), profile{Name: "Ada"}, 200*time.Millisecond)
		expectName(t, token, "Ada")

		time.Sleep(300 * time.Millisecond)
		expectGone(t, token)
	})

	t.Run("fails for an unknown token", func(t *testing.T) {
		expectGone(t, "nope")
	})
}

func TestExtend(t *testing.T) {
	t.Run("gives the session a new lifetime from now", func(t *testing.T) {
		token := commission(t, testKey(t, "user"), profile{Name: "Ada"}, 200*time.Millisecond)
		time.Sleep(100 * time.Millisecond)

		var p profile
		if err := testStore.Extend(ctx, token, 300*time.Millisecond, &p); err != nil {
			t.Fatal(err)
		}
		if p.Name != "Ada" {
			t.Errorf("expected name %q, got %q", "Ada", p.Name)
		}

		// past the original lifetime, within the new one
		time.Sleep(150 * time.Millisecond)
		expectName(t, token, "Ada")

		time.Sleep(250 * time.Millisecond)
		expectGone(t, token)
	})

	t.Run("keeps the index alive as long as the session", func(t *testing.T) {
		token := commission(t, testKey(t, "user-2"), profile{}, time.Second)
		if err := testStore.Extend(ctx, token, time.Minute, &profile{}); err != nil {
			t.Fatal(err)
		}

		ttl, err := client.PTTL(ctx, indexKey(testKey(t, "user-2"))).Result()
		if err != nil {
			t.Fatal(err)
		}
		if ttl < 50*time.Second {
			t.Errorf("expected the index to live about a minute, got %v", ttl)
		}
	})

	t.Run("can't bring back an expired session", func(t *testing.T) {
		token := commission(t, testKey(t, "user-3"), profile{}, 100*time.Millisecond)
		time.Sleep(200 * time.Millisecond)

		if err := testStore.Extend(ctx, token, time.Minute, &profile{}); err != ErrTokenNotFound {
			t.Errorf("expected ErrTokenNotFound, got %v", err)
		}
	})
}

func TestReset(t *testing.T) {
	t.Run("updates every session of the key and keeps their lifetimes", func(t *testing.T) {
		phone := commission(t, testKey(t, "user"), profile{Role: "member"}, 300*time.Millisecond)
		laptop := commission(t, testKey(t, "user"), profile{Role: "member"}, 300*time.Millisecond)
		other := commission(t, testKey(t, "someone-else"), profile{Role: "member"}, time.Minute)

		if err := testStore.Reset(ctx, testKey(t, "user"), profile{Role: "admin"}); err != nil {
			t.Fatal(err)
		}

		for _, token := range []string{phone, laptop} {
			var p profile
			if err := testStore.Peek(ctx, token, &p); err != nil {
				t.Fatal(err)
			}
			if p.Role != "admin" {
				t.Errorf("expected role admin, got %q", p.Role)
			}
		}

		var p profile
		if err := testStore.Peek(ctx, other, &p); err != nil {
			t.Fatal(err)
		}
		if p.Role != "member" {
			t.Errorf("expected another key's session untouched, got role %q", p.Role)
		}

		time.Sleep(400 * time.Millisecond)
		expectGone(t, phone)
		expectGone(t, laptop)
	})

	t.Run("does nothing for a key without sessions", func(t *testing.T) {
		if err := testStore.Reset(ctx, testKey(t, "nobody"), profile{}); err != nil {
			t.Errorf("expected no error, got %v", err)
		}
	})
}

func TestDecommission(t *testing.T) {
	t.Run("ends only that session and returns its data", func(t *testing.T) {
		phone := commission(t, testKey(t, "user"), profile{Name: "phone"}, time.Minute)
		laptop := commission(t, testKey(t, "user"), profile{Name: "laptop"}, time.Minute)

		var p profile
		if err := testStore.Decommission(ctx, phone, &p); err != nil {
			t.Fatal(err)
		}
		if p.Name != "phone" {
			t.Errorf("expected name %q, got %q", "phone", p.Name)
		}

		expectGone(t, phone)
		expectName(t, laptop, "laptop")

		members, err := client.SMembers(ctx, indexKey(testKey(t, "user"))).Result()
		if err != nil {
			t.Fatal(err)
		}
		if len(members) != 1 || members[0] != laptop {
			t.Errorf("expected only the laptop token in the index, got %v", members)
		}
	})

	t.Run("fails for an unknown token", func(t *testing.T) {
		if err := testStore.Decommission(ctx, "nope", &profile{}); err != ErrTokenNotFound {
			t.Errorf("expected ErrTokenNotFound, got %v", err)
		}
	})
}

func TestRevoke(t *testing.T) {
	t.Run("ends every session of the key", func(t *testing.T) {
		phone := commission(t, testKey(t, "user"), profile{}, time.Minute)
		laptop := commission(t, testKey(t, "user"), profile{}, time.Minute)
		other := commission(t, testKey(t, "someone-else"), profile{Name: "other"}, time.Minute)

		if err := testStore.Revoke(ctx, testKey(t, "user")); err != nil {
			t.Fatal(err)
		}

		expectGone(t, phone)
		expectGone(t, laptop)
		expectName(t, other, "other")

		if n, _ := client.Exists(ctx, indexKey(testKey(t, "user"))).Result(); n != 0 {
			t.Error("expected the index to be gone")
		}
	})

	t.Run("does nothing for a key without sessions", func(t *testing.T) {
		if err := testStore.Revoke(ctx, testKey(t, "nobody")); err != nil {
			t.Errorf("expected no error, got %v", err)
		}
	})
}
