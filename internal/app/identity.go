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

// identityParts is what other modules of the api role share with identity.
type identityParts struct {
	accounts *identity.Service
	queue    *asynq.Client // the caller closes it
	mail     *notification.Service
	phones   *crypto.Cipher
	limiter  *ratelimit.Limiter
}

// newIdentity wires the identity module of the api role.
func newIdentity(cfg *config.Config, store *db.Store, rdb *redis.Client, clk clock.Clock) (identityParts, error) {
	hasher, err := crypto.NewPasswordHasher(crypto.DefaultPasswordParams, passwordConcurrency)
	if err != nil {
		return identityParts{}, err
	}
	phones, err := crypto.NewCipher(cfg.PhoneEnc.Keys, cfg.PhoneEnc.ActiveID)
	if err != nil {
		return identityParts{}, err
	}
	opt, err := asynq.ParseRedisURI(cfg.RedisURL.Reveal())
	if err != nil {
		return identityParts{}, errors.New("redis: invalid URL")
	}
	client := asynq.NewClient(opt)
	events := audit.NewSystemEvents(store, clk)
	// The api only requests email; the worker sends it.
	mail := notification.NewService(notification.Config{
		Store: store, Outbox: outbox.NewWriter(store, clk), Events: events, Clock: clk,
		Queue: client, WebURL: cfg.WebBaseURL,
	})
	limiter := ratelimit.New(rdb, string(cfg.Env), clk)
	accounts := identity.New(identity.Config{
		Store: store, Redis: rdb, Env: string(cfg.Env), Clock: clk, Hasher: hasher, Phones: phones,
		Limiter: limiter, Emails: mail,
		Audit: audit.NewRepository(store), Events: events,
		JWTKeys: cfg.JWT.Keys, JWTKeyID: cfg.JWT.ActiveID, TokenKey: cfg.TokenHMAC.Keys[cfg.TokenHMAC.ActiveID],
	})
	return identityParts{accounts, client, mail, phones, limiter}, nil
}
