package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/redisx"
)

// Purposes of an emailed token.
const (
	purposeVerify = "verify"
	purposeReset  = "reset"
)

var tokenTTL = map[string]time.Duration{purposeVerify: 24 * time.Hour, purposeReset: time.Hour}

var errTokenGone = errors.New("identity: token is unknown, used or expired")

// emailTokens keeps one-time tokens in Redis, by hash (LLD 05 section 5).
type emailTokens struct {
	rdb redis.Cmdable
	env string
}

type tokenData struct {
	UserID  uuid.UUID `json:"uid"`
	Purpose string    `json:"purpose"`
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func (t emailTokens) key(hash string) string { return redisx.Key(t.env, "emailtok", hash) }

func (t emailTokens) pointer(user uuid.UUID, purpose string) string {
	return redisx.Key(t.env, "emailtok", "user", user.String(), purpose)
}

// issue replaces the user's token of this purpose: the newest link wins.
var issueScript = redis.NewScript(`
local old = redis.call('GET', KEYS[2])
if old then redis.call('DEL', ARGV[4] .. old) end
redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
redis.call('SET', KEYS[2], ARGV[3], 'EX', ARGV[2])
return 1
`)

func (t emailTokens) issue(ctx context.Context, user uuid.UUID, purpose string) (string, error) {
	token := randomToken()
	hash := hashToken(token)
	raw, err := json.Marshal(tokenData{user, purpose})
	if err != nil {
		return "", err
	}
	err = issueScript.Run(ctx, t.rdb, []string{t.key(hash), t.pointer(user, purpose)},
		raw, int(tokenTTL[purpose].Seconds()), hash, t.key("")).Err()
	return token, err
}

func decodeToken(raw, purpose string, err error) (uuid.UUID, error) {
	if errors.Is(err, redis.Nil) {
		return uuid.Nil, errTokenGone
	}
	if err != nil {
		return uuid.Nil, err
	}
	var d tokenData
	if json.Unmarshal([]byte(raw), &d) != nil || d.Purpose != purpose {
		return uuid.Nil, errTokenGone
	}
	return d.UserID, nil
}

// peek reads a token without using it.
func (t emailTokens) peek(ctx context.Context, token, purpose string) (uuid.UUID, error) {
	raw, err := t.rdb.Get(ctx, t.key(hashToken(token))).Result()
	return decodeToken(raw, purpose, err)
}

// redeem uses a token: it works once.
func (t emailTokens) redeem(ctx context.Context, token, purpose string) (uuid.UUID, error) {
	raw, err := t.rdb.GetDel(ctx, t.key(hashToken(token))).Result()
	user, err := decodeToken(raw, purpose, err)
	if err == nil {
		// Best effort: a stale pointer only deletes a key that is gone.
		_ = t.rdb.Del(ctx, t.pointer(user, purpose)).Err()
	}
	return user, err
}

func (t emailTokens) revoke(ctx context.Context, user uuid.UUID, purpose string) {
	if hash, err := t.rdb.GetDel(ctx, t.pointer(user, purpose)).Result(); err == nil {
		_ = t.rdb.Del(ctx, t.key(hash)).Err()
	}
}
