// Package crypto holds the cryptographic helpers: HMAC for tokens at rest,
// AES-256-GCM with key ids for phone numbers, and Argon2id for passwords.
package crypto

import (
	"crypto/hmac"
	"crypto/sha256"
)

// HMAC returns HMAC-SHA-256(data) under key. It is how access and refresh
// tokens are stored: the database never holds a raw token.
func HMAC(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// EqualMAC compares two MACs in constant time.
func EqualMAC(a, b []byte) bool { return hmac.Equal(a, b) }
