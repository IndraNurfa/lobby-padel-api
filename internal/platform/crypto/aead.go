package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"strconv"
)

// Errors returned by Decrypt. They are deliberately coarse: callers must not
// distinguish tampering from a wrong AAD.
var (
	ErrUnknownKey = errors.New("crypto: unknown key id")
	ErrDecrypt    = errors.New("crypto: decryption failed")
	ErrMalformed  = errors.New("crypto: malformed ciphertext")
)

const (
	keyIDLen = 1
	nonceLen = 12
	tagLen   = 16
)

// Cipher encrypts with the active key and decrypts with any known key.
// Wire format: key_id (1 byte) | nonce (12 bytes) | ciphertext + tag.
// The additional authenticated data (for example the owning row id) binds a
// ciphertext to its row so it cannot be moved elsewhere.
type Cipher struct {
	aeads  map[byte]cipher.AEAD
	active byte
}

// NewCipher builds a Cipher from keys by id. Ids must be integers 1 to 255 and
// every key exactly 32 bytes (AES-256). activeID must be one of the ids.
func NewCipher(keys map[string][]byte, activeID string) (*Cipher, error) {
	c := &Cipher{aeads: make(map[byte]cipher.AEAD, len(keys))}
	for id, key := range keys {
		n, err := strconv.Atoi(id)
		if err != nil || n < 1 || n > 255 {
			return nil, fmt.Errorf("crypto: key id %q must be an integer from 1 to 255", id)
		}
		if len(key) != 32 {
			return nil, fmt.Errorf("crypto: key %q must be 32 bytes", id)
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		c.aeads[byte(n)] = aead
	}
	a, err := strconv.Atoi(activeID)
	if err != nil || a < 1 || a > 255 {
		return nil, fmt.Errorf("crypto: active key id %q is invalid", activeID)
	}
	if _, ok := c.aeads[byte(a)]; !ok {
		return nil, fmt.Errorf("crypto: active key id %q is not in the keyring", activeID)
	}
	c.active = byte(a)
	return c, nil
}

// Encrypt seals plaintext under the active key with a fresh random nonce.
func (c *Cipher) Encrypt(plaintext, aad []byte) ([]byte, error) {
	nonce := make([]byte, nonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("crypto: nonce: %w", err)
	}
	out := make([]byte, 0, keyIDLen+nonceLen+len(plaintext)+tagLen)
	out = append(out, c.active)
	out = append(out, nonce...)
	return c.aeads[c.active].Seal(out, nonce, plaintext, aad), nil
}

// Decrypt opens a value produced by Encrypt, using the key named in its header.
func (c *Cipher) Decrypt(blob, aad []byte) ([]byte, error) {
	if len(blob) < keyIDLen+nonceLen+tagLen {
		return nil, ErrMalformed
	}
	aead, ok := c.aeads[blob[0]]
	if !ok {
		return nil, ErrUnknownKey
	}
	nonce := blob[keyIDLen : keyIDLen+nonceLen]
	pt, err := aead.Open(nil, nonce, blob[keyIDLen+nonceLen:], aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
}

// KeyID returns the key id a ciphertext was sealed with, so a re-encryption
// job can find rows that are not on the active key.
func (c *Cipher) KeyID(blob []byte) (byte, bool) {
	if len(blob) == 0 {
		return 0, false
	}
	return blob[0], true
}

// ActiveKeyID returns the id used for new ciphertexts.
func (c *Cipher) ActiveKeyID() byte { return c.active }
