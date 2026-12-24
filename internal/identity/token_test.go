package identity

import (
	"bytes"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAccessTokens(t *testing.T) {
	key := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)
	uid, sid := uuid.New(), uuid.New()
	signer := jwtSigner{keys: map[string][]byte{"k1": key(1)}, active: "k1"}
	tok, err := signer.sign(uid, sid, "PLAYER", now, now.Add(5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	again, _ := signer.sign(uid, sid, "PLAYER", now, now.Add(5*time.Minute))
	if tok == again {
		t.Error("two tokens of the same instant must differ, or a refresh would not retire the old one")
	}
	if u, s, err := signer.parse(tok, now.Add(time.Minute)); err != nil || u != uid || s != sid {
		t.Errorf("parse: %v %v %v", u, s, err)
	}
	for name, bad := range map[string]func() error{
		"expired":  func() error { _, _, err := signer.parse(tok, now.Add(6*time.Minute)); return err },
		"tampered": func() error { _, _, err := signer.parse(tok[:len(tok)-2]+"xx", now); return err },
		"retired key": func() error {
			_, _, err := jwtSigner{keys: map[string][]byte{"k2": key(2)}, active: "k2"}.parse(tok, now)
			return err
		},
		"unsigned": func() error {
			_, _, err := signer.parse("eyJhbGciOiJub25lIiwia2lkIjoiazEifQ.eyJzdWIiOiJ4In0.", now)
			return err
		},
	} {
		if bad() == nil {
			t.Errorf("%s token accepted", name)
		}
	}
	// Rotation: a new active key still accepts tokens of the previous one.
	rotated := jwtSigner{keys: map[string][]byte{"k1": key(1), "k2": key(2)}, active: "k2"}
	if _, _, err := rotated.parse(tok, now); err != nil {
		t.Errorf("after rotation: %v", err)
	}
}
