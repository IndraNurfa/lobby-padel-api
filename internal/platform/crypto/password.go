package crypto

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// PasswordParams are the Argon2id cost parameters.
type PasswordParams struct {
	MemoryKiB   uint32
	Iterations  uint32
	Parallelism uint8
	SaltLen     uint32
	KeyLen      uint32
}

// DefaultPasswordParams follow LLD 05: m=64 MiB, t=3, p=2, 16-byte salt.
// To be tuned to about 100 ms on the target host at deployment.
var DefaultPasswordParams = PasswordParams{MemoryKiB: 64 * 1024, Iterations: 3, Parallelism: 2, SaltLen: 16, KeyLen: 32}

// Bounds applied to parameters read from a stored hash, so a corrupted or
// hostile value cannot make Verify allocate unbounded memory.
const (
	maxMemoryKiB   = 512 * 1024
	maxIterations  = 10
	maxParallelism = 16
)

// ErrInvalidHash means the stored hash is not a usable Argon2id PHC string.
var ErrInvalidHash = errors.New("crypto: invalid password hash")

// PasswordHasher hashes and verifies passwords. A semaphore bounds concurrent
// operations so a login flood cannot exhaust memory.
type PasswordHasher struct {
	params PasswordParams
	sem    chan struct{}
	dummy  string
}

// NewPasswordHasher creates a hasher allowing at most maxConcurrent operations
// at once (LLD 05 suggests 4).
func NewPasswordHasher(p PasswordParams, maxConcurrent int) (*PasswordHasher, error) {
	if maxConcurrent < 1 {
		return nil, errors.New("crypto: maxConcurrent must be at least 1")
	}
	h := &PasswordHasher{params: p, sem: make(chan struct{}, maxConcurrent)}
	d, err := h.hash("dummy-password-for-timing-equalisation")
	if err != nil {
		return nil, err
	}
	h.dummy = d
	return h, nil
}

func (h *PasswordHasher) acquire(ctx context.Context) error {
	select {
	case h.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *PasswordHasher) release() { <-h.sem }

// Hash returns a PHC-format Argon2id hash with a random salt.
func (h *PasswordHasher) Hash(ctx context.Context, password string) (string, error) {
	if err := h.acquire(ctx); err != nil {
		return "", err
	}
	defer h.release()
	return h.hash(password)
}

func (h *PasswordHasher) hash(password string) (string, error) {
	salt := make([]byte, h.params.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("crypto: salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, h.params.Iterations, h.params.MemoryKiB, h.params.Parallelism, h.params.KeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, h.params.MemoryKiB, h.params.Iterations, h.params.Parallelism,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// Verify checks a password against a PHC string using the parameters stored in
// the hash. needsRehash is true when those parameters are weaker than the
// current ones, so the caller can upgrade the hash after a successful login.
func (h *PasswordHasher) Verify(ctx context.Context, password, encoded string) (ok, needsRehash bool, err error) {
	p, salt, want, err := parsePHC(encoded)
	if err != nil {
		return false, false, err
	}
	if err := h.acquire(ctx); err != nil {
		return false, false, err
	}
	defer h.release()
	got := argon2.IDKey([]byte(password), salt, p.Iterations, p.MemoryKiB, p.Parallelism, uint32(len(want))) //nolint:gosec // length bounded to 16..64 by parsePHC
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return false, false, nil
	}
	cur := h.params
	needsRehash = p.MemoryKiB < cur.MemoryKiB || p.Iterations < cur.Iterations || p.Parallelism < cur.Parallelism
	return true, needsRehash, nil
}

// VerifyDummy spends the same effort as a real verification and always reports
// false. Call it when the user does not exist so response time does not reveal
// whether an email is registered.
func (h *PasswordHasher) VerifyDummy(ctx context.Context, password string) error {
	_, _, err := h.Verify(ctx, password, h.dummy)
	return err
}

func parsePHC(s string) (p PasswordParams, salt, key []byte, err error) {
	parts := strings.Split(s, "$")
	// "", "argon2id", "v=19", "m=..,t=..,p=..", salt, key
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return p, nil, nil, ErrInvalidHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return p, nil, nil, ErrInvalidHash
	}
	for _, kv := range strings.Split(parts[3], ",") {
		k, v, found := strings.Cut(kv, "=")
		n, perr := strconv.ParseUint(v, 10, 32)
		if !found || perr != nil {
			return p, nil, nil, ErrInvalidHash
		}
		switch k {
		case "m":
			p.MemoryKiB = uint32(n)
		case "t":
			p.Iterations = uint32(n)
		case "p":
			if n > 255 {
				return p, nil, nil, ErrInvalidHash
			}
			p.Parallelism = uint8(n)
		default:
			return p, nil, nil, ErrInvalidHash
		}
	}
	if p.MemoryKiB < 8 || p.MemoryKiB > maxMemoryKiB || p.Iterations < 1 || p.Iterations > maxIterations ||
		p.Parallelism < 1 || p.Parallelism > maxParallelism {
		return p, nil, nil, ErrInvalidHash
	}
	salt, err = base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 8 {
		return p, nil, nil, ErrInvalidHash
	}
	key, err = base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(key) < 16 || len(key) > 64 {
		return p, nil, nil, ErrInvalidHash
	}
	return p, salt, key, nil
}
