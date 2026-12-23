package redisrelay_test

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/rodrigocelsius/go-nitro/modules/notify/redisrelay/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
)

var _ notify.Relay = (*redisrelay.Relay)(nil)

func TestPublishSubscribe(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	a := redisrelay.New(rdb, redisrelay.WithChannel("app1"))
	b := redisrelay.New(rdb, redisrelay.WithChannel("app1"))
	other := redisrelay.New(rdb, redisrelay.WithChannel("app2"))
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan string, 4)
	done := make(chan error, 1)
	go func() { done <- b.Subscribe(ctx, func(m []byte) { got <- string(m) }) }()
	deadline := time.Now().Add(2 * time.Second)
	for mr.PubSubNumSub("app1")["app1"] == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := other.Publish(ctx, []byte("elsewhere")); err != nil {
		t.Fatal(err)
	}
	if err := a.Publish(ctx, []byte(`{"e":1}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-got:
		if m != `{"e":1}` {
			t.Fatalf("got %q", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no message")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
