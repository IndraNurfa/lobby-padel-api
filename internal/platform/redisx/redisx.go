// Package redisx opens the Redis client and builds namespaced keys.
// Redis holds queues, rate limits and email tokens only; it is never a cache
// of application data (ADR 0005).
package redisx

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// Open parses the URL, applies conservative timeouts and pings. The URL is
// never included in returned errors (it may hold a password).
func Open(ctx context.Context, url string) (*redis.Client, error) {
	opt, err := redis.ParseURL(url)
	if err != nil {
		return nil, errors.New("redis: invalid URL")
	}
	opt.DialTimeout = 2 * time.Second
	opt.ReadTimeout = time.Second
	opt.WriteTimeout = time.Second
	opt.MaxRetries = 1
	c := redis.NewClient(opt)
	if err := Ping(ctx, c); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// Ping checks connectivity (used by readiness).
func Ping(ctx context.Context, c *redis.Client) error {
	if err := c.Ping(ctx).Err(); err != nil {
		return errors.New("redis: ping failed")
	}
	return nil
}

// Key builds a namespaced key: lp:{env}:{part}:{part}... Parts must not
// contain ":" so keys stay unambiguous; any ":" is replaced by "_".
func Key(env string, parts ...string) string {
	clean := make([]string, 0, len(parts)+2)
	clean = append(clean, "lp", env)
	for _, p := range parts {
		clean = append(clean, strings.ReplaceAll(p, ":", "_"))
	}
	return strings.Join(clean, ":")
}
