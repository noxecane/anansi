package api

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/noxecane/anansi/sessions"
	"github.com/noxecane/anansi/tokens"
	"github.com/redis/go-redis/v9"
)

var store *sessions.Manager

const (
	secret = "ot4EvohHaeSeeshoo1eih7oow0FooWee"
	scheme = "Test"
)

func TestMain(m *testing.M) {
	var err error

	// REDIS_TEST_URL defaults to db 15 on a local Redis without a password
	url := os.Getenv("REDIS_TEST_URL")
	if url == "" {
		url = "redis://localhost:6379/15"
	}

	opts, err := redis.ParseURL(url)
	if err != nil {
		panic(err)
	}
	client := redis.NewClient(opts)

	// test the connection
	_, err = client.Ping(context.Background()).Result()
	if err != nil {
		panic(err)
	}

	store = sessions.NewManager(
		tokens.NewStore(client, []byte(secret)), []byte(secret), sessions.Config{
			BearerDuration: time.Minute,
			HeadlessScheme: scheme,
		},
	)

	defer os.Exit(m.Run())

	if err := client.Close(); err != nil {
		panic(err)
	}
}
