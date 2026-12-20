package crypto

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func key(fill byte) []byte { return bytes.Repeat([]byte{fill}, 32) }

func TestHMAC(t *testing.T) {
	a := HMAC(key(1), "token-a")
	if len(a) != 32 {
		t.Fatalf("len %d", len(a))
	}
	if !EqualMAC(a, HMAC(key(1), "token-a")) {
		t.Error("same key and data must match")
	}
	if EqualMAC(a, HMAC(key(1), "token-b")) {
		t.Error("different data must not match")
	}
	if EqualMAC(a, HMAC(key(2), "token-a")) {
		t.Error("different key must not match")
	}
	// RFC 4231 test case 2.
	got := HMAC([]byte("Jefe"), "what do ya want for nothing?")
	want := "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843"
	if hexs(got) != want {
		t.Errorf("RFC 4231 vector: %s", hexs(got))
	}
}

func hexs(b []byte) string {
	const d = "0123456789abcdef"
	var sb strings.Builder
	for _, c := range b {
		sb.WriteByte(d[c>>4])
		sb.WriteByte(d[c&15])
	}
	return sb.String()
}

func newCipher(t *testing.T) *Cipher {
	t.Helper()
	c, err := NewCipher(map[string][]byte{"1": key(1), "2": key(2)}, "2")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCipherRoundTrip(t *testing.T) {
	c := newCipher(t)
	aad := []byte("user-123")
	ct, err := c.Encrypt([]byte("+6281234567890"), aad)
	if err != nil {
		t.Fatal(err)
	}
	if ct[0] != 2 {
		t.Errorf("header key id = %d, want active key 2", ct[0])
	}
	if bytes.Contains(ct, []byte("6281234567890")) {
		t.Error("ciphertext contains plaintext")
	}
	pt, err := c.Decrypt(ct, aad)
	if err != nil || string(pt) != "+6281234567890" {
		t.Fatalf("round trip: %q %v", pt, err)
	}
	if id, ok := c.KeyID(ct); !ok || id != 2 || c.ActiveKeyID() != 2 {
		t.Errorf("KeyID wrong: %d %v", id, ok)
	}
}

func TestCipherFreshNonce(t *testing.T) {
	c := newCipher(t)
	a, _ := c.Encrypt([]byte("same"), nil)
	b, _ := c.Encrypt([]byte("same"), nil)
	if bytes.Equal(a, b) {
		t.Error("two encryptions of the same value must differ (fresh nonce)")
	}
}

func TestCipherEmptyPlaintext(t *testing.T) {
	c := newCipher(t)
	ct, err := c.Encrypt(nil, []byte("a"))
	if err != nil {
		t.Fatal(err)
	}
	pt, err := c.Decrypt(ct, []byte("a"))
	if err != nil || len(pt) != 0 {
		t.Errorf("%q %v", pt, err)
	}
}

func TestCipherFailures(t *testing.T) {
	c := newCipher(t)
	aad := []byte("user-1")
	ct, _ := c.Encrypt([]byte("secret"), aad)

	t.Run("aad mismatch", func(t *testing.T) {
		if _, err := c.Decrypt(ct, []byte("user-2")); !errors.Is(err, ErrDecrypt) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("tampered ciphertext", func(t *testing.T) {
		for i := range ct {
			if i == 0 {
				continue // header byte is covered by the key id test
			}
			bad := append([]byte(nil), ct...)
			bad[i] ^= 0x01
			if _, err := c.Decrypt(bad, aad); !errors.Is(err, ErrDecrypt) {
				t.Fatalf("flip at byte %d accepted: %v", i, err)
			}
		}
	})
	t.Run("unknown key id", func(t *testing.T) {
		bad := append([]byte(nil), ct...)
		bad[0] = 9
		if _, err := c.Decrypt(bad, aad); !errors.Is(err, ErrUnknownKey) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("key id swapped to another real key", func(t *testing.T) {
		bad := append([]byte(nil), ct...)
		bad[0] = 1
		if _, err := c.Decrypt(bad, aad); !errors.Is(err, ErrDecrypt) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("truncated", func(t *testing.T) {
		for _, n := range []int{0, 1, 12, 28} {
			if _, err := c.Decrypt(ct[:n], aad); !errors.Is(err, ErrMalformed) {
				t.Errorf("len %d: %v", n, err)
			}
		}
	})
}

func TestCipherRotation(t *testing.T) {
	old, _ := NewCipher(map[string][]byte{"1": key(1)}, "1")
	ct, _ := old.Encrypt([]byte("phone"), []byte("u"))
	rotated, err := NewCipher(map[string][]byte{"1": key(1), "2": key(2)}, "2")
	if err != nil {
		t.Fatal(err)
	}
	pt, err := rotated.Decrypt(ct, []byte("u"))
	if err != nil || string(pt) != "phone" {
		t.Fatalf("old data must stay readable: %v", err)
	}
	if id, _ := rotated.KeyID(ct); id == rotated.ActiveKeyID() {
		t.Error("old ciphertext should be detectable as not on the active key")
	}
	if _, err := (&Cipher{}).Decrypt(ct, nil); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("empty keyring: %v", err)
	}
}

func TestNewCipherValidation(t *testing.T) {
	cases := map[string]struct {
		keys   map[string][]byte
		active string
	}{
		"short key":           {map[string][]byte{"1": make([]byte, 16)}, "1"},
		"id zero":             {map[string][]byte{"0": key(1)}, "0"},
		"id too big":          {map[string][]byte{"256": key(1)}, "256"},
		"id not numeric":      {map[string][]byte{"a": key(1)}, "a"},
		"active missing":      {map[string][]byte{"1": key(1)}, "2"},
		"active not a number": {map[string][]byte{"1": key(1)}, "x"},
	}
	for name, c := range cases {
		if _, err := NewCipher(c.keys, c.active); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

// Fast parameters keep tests quick; the defaults are checked separately.
var fast = PasswordParams{MemoryKiB: 64, Iterations: 1, Parallelism: 1, SaltLen: 16, KeyLen: 32}

func newHasher(t *testing.T, p PasswordParams, n int) *PasswordHasher {
	t.Helper()
	h, err := NewPasswordHasher(p, n)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestPasswordHashAndVerify(t *testing.T) {
	ctx := context.Background()
	h := newHasher(t, fast, 2)
	enc, err := h.Hash(ctx, "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(enc, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Errorf("not a PHC string with parameters: %s", enc)
	}
	if strings.Contains(enc, "correct horse") {
		t.Error("hash contains the password")
	}
	ok, rehash, err := h.Verify(ctx, "correct horse battery staple", enc)
	if err != nil || !ok || rehash {
		t.Errorf("verify right password: %v %v %v", ok, rehash, err)
	}
	ok, _, err = h.Verify(ctx, "wrong", enc)
	if err != nil || ok {
		t.Errorf("verify wrong password: %v %v", ok, err)
	}
	enc2, _ := h.Hash(ctx, "correct horse battery staple")
	if enc == enc2 {
		t.Error("salts must differ")
	}
}

func TestPasswordRehashWhenParamsRaised(t *testing.T) {
	ctx := context.Background()
	weak := newHasher(t, fast, 1)
	enc, _ := weak.Hash(ctx, "pw")
	strong := newHasher(t, PasswordParams{MemoryKiB: 128, Iterations: 2, Parallelism: 1, SaltLen: 16, KeyLen: 32}, 1)
	ok, rehash, err := strong.Verify(ctx, "pw", enc)
	if err != nil || !ok || !rehash {
		t.Errorf("old hash must verify and be flagged: %v %v %v", ok, rehash, err)
	}
}

func TestPasswordInvalidHashes(t *testing.T) {
	ctx := context.Background()
	h := newHasher(t, fast, 1)
	good, _ := h.Hash(ctx, "pw")
	bad := []string{
		"", "plaintext", "$argon2i$v=19$m=64,t=1,p=1$c2FsdHNhbHRzYWx0$AAAAAAAAAAAAAAAAAAAAAA",
		"$argon2id$v=18$m=64,t=1,p=1$c2FsdHNhbHRzYWx0$AAAAAAAAAAAAAAAAAAAAAA",
		"$argon2id$v=19$m=99999999,t=1,p=1$c2FsdHNhbHRzYWx0$AAAAAAAAAAAAAAAAAAAAAA", // memory bomb
		"$argon2id$v=19$m=64,t=999,p=1$c2FsdHNhbHRzYWx0$AAAAAAAAAAAAAAAAAAAAAA",
		"$argon2id$v=19$m=64,t=1,p=0$c2FsdHNhbHRzYWx0$AAAAAAAAAAAAAAAAAAAAAA",
		"$argon2id$v=19$m=64,t=1,p=1$!!!$AAAAAAAAAAAAAAAAAAAAAA",
		"$argon2id$v=19$m=64,t=1,p=1$c2FsdHNhbHRzYWx0",
		strings.Replace(good, "m=64", "x=64", 1),
	}
	for _, b := range bad {
		if _, _, err := h.Verify(ctx, "pw", b); !errors.Is(err, ErrInvalidHash) {
			t.Errorf("%q: got %v", b, err)
		}
	}
}

func TestVerifyDummy(t *testing.T) {
	h := newHasher(t, fast, 1)
	if err := h.VerifyDummy(context.Background(), "anything"); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrencyIsBounded(t *testing.T) {
	// A hasher with one slot, held by a blocked caller, must make others wait
	// and honour context cancellation.
	h := newHasher(t, fast, 1)
	h.sem <- struct{}{} // occupy the only slot
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := h.Hash(ctx, "pw"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Hash while saturated: %v", err)
	}
	if _, _, err := h.Verify(ctx, "pw", h.dummy); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Verify while saturated: %v", err)
	}
	<-h.sem
	if _, err := h.Hash(context.Background(), "pw"); err != nil {
		t.Errorf("after release: %v", err)
	}
}

func TestNeverMoreThanLimitInFlight(t *testing.T) {
	const limit = 3
	h := newHasher(t, fast, limit)
	var inFlight, peak atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := h.acquire(context.Background()); err != nil {
				return
			}
			n := inFlight.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
			inFlight.Add(-1)
			h.release()
		}()
	}
	wg.Wait()
	if peak.Load() > limit {
		t.Errorf("peak %d exceeds limit %d", peak.Load(), limit)
	}
}

func TestNewPasswordHasherRejectsZeroConcurrency(t *testing.T) {
	if _, err := NewPasswordHasher(fast, 0); err == nil {
		t.Error("expected error")
	}
}

func TestDefaultParamsMatchDesign(t *testing.T) {
	p := DefaultPasswordParams
	if p.MemoryKiB != 64*1024 || p.Iterations != 3 || p.Parallelism != 2 || p.SaltLen != 16 {
		t.Errorf("defaults drifted from LLD 05: %+v", p)
	}
}
