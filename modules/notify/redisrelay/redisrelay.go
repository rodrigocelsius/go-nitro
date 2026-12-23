// Package redisrelay shares notify's feed events across replicas through
// Redis pub/sub, so a stream open on one replica hears what another
// delivered:
//
//	rdb := redis.NewClient(&redis.Options{Addr: "localhost:6379"})
//	n, _ := notify.New(cfg, notify.WithRelay(redisrelay.New(rdb)), …)
//
// Messages carry feed items (titles, bodies) and ids, never contact data;
// use a Redis reachable only by the app, with TLS and a password.
package redisrelay

import (
	"context"

	"github.com/redis/go-redis/v9"
)

// DefaultChannel is the pub/sub channel.
const DefaultChannel = "nitro:notify:feed"

// Relay implements notify.Relay.
type Relay struct {
	rdb     redis.UniversalClient
	channel string
}

// Option customizes New.
type Option func(*Relay)

// WithChannel changes the channel (one per app sharing a Redis).
func WithChannel(c string) Option { return func(r *Relay) { r.channel = c } }

// New returns a Relay on rdb.
func New(rdb redis.UniversalClient, opts ...Option) *Relay {
	r := &Relay{rdb: rdb, channel: DefaultChannel}
	for _, o := range opts {
		o(r)
	}
	return r
}

// Publish sends msg to every replica.
func (r *Relay) Publish(ctx context.Context, msg []byte) error {
	return r.rdb.Publish(ctx, r.channel, msg).Err()
}

// Subscribe calls handle for every message until ctx is done or the
// subscription breaks (notify subscribes again).
func (r *Relay) Subscribe(ctx context.Context, handle func(msg []byte)) error {
	sub := r.rdb.Subscribe(ctx, r.channel)
	defer sub.Close()
	if _, err := sub.Receive(ctx); err != nil {
		return err
	}
	ch := sub.Channel()
	for {
		select {
		case <-ctx.Done():
			return nil
		case m, ok := <-ch:
			if !ok {
				return nil
			}
			handle([]byte(m.Payload))
		}
	}
}
