package app

import (
	"errors"

	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/identity"
	"github.com/IndraNurfa/lobby-padel-api/internal/notification"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/config"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/crypto"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/outbox"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/ratelimit"
)

// passwordConcurrency bounds Argon2 memory use (LLD 05 section 1).
const passwordConcurrency = 4

// newIdentity wires the identity module of the api role. The returned queue
// client must be closed by the caller.
func newIdentity(cfg *config.Config, store *db.Store, rdb *redis.Client, clk clock.Clock) (*identity.Service, *asynq.Client, error) {
	hasher, err := crypto.NewPasswordHasher(crypto.DefaultPasswordParams, passwordConcurrency)
	if err != nil {
		return nil, nil, err
	}
	phones, err := crypto.NewCipher(cfg.PhoneEnc.Keys, cfg.PhoneEnc.ActiveID)
	if err != nil {
		return nil, nil, err
	}
	opt, err := asynq.ParseRedisURI(cfg.RedisURL.Reveal())
	if err != nil {
		return nil, nil, errors.New("redis: invalid URL")
	}
	client := asynq.NewClient(opt)
	events := audit.NewSystemEvents(store, clk)
	// The api only requests email; the worker sends it.
	mail := notification.NewService(notification.Config{
		Store: store, Outbox: outbox.NewWriter(store, clk), Events: events, Clock: clk,
		Queue: client, WebURL: cfg.WebBaseURL,
	})
	return identity.New(identity.Config{
		Store: store, Redis: rdb, Env: string(cfg.Env), Clock: clk, Hasher: hasher, Phones: phones,
		Limiter: ratelimit.New(rdb, string(cfg.Env), clk), Emails: mail,
		Audit: audit.NewRepository(store), Events: events,
		JWTKeys: cfg.JWT.Keys, JWTKeyID: cfg.JWT.ActiveID, TokenKey: cfg.TokenHMAC.Keys[cfg.TokenHMAC.ActiveID],
	}), client, nil
}
